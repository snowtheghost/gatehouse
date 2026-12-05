package e2e

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// cxImport uploads csv to w's event as its owner (multipart, field "file"). It never
// touches t, so it is safe from many goroutines.
func cxImport(w ordWorld, csv string) (resp, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "attendees.csv")
	if err != nil {
		return resp{}, err
	}
	if _, err := fw.Write([]byte(csv)); err != nil {
		return resp{}, err
	}
	if err := mw.Close(); err != nil {
		return resp{}, err
	}
	req, err := http.NewRequest("POST", w.base+"/api/orgs/"+w.orgID+"/events/"+w.eventID+"/attendees/import", &buf)
	if err != nil {
		return resp{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+w.owner)
	res, err := httpc.Do(req)
	if err != nil {
		return resp{}, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	return resp{res.StatusCode, res.Header, b}, err
}

// A cancel racing CSV imports and refunds on an event with three ticket types and paid
// orders on each. An import locks the ticket types it names in ascending id order without
// the event row, so the cancel must take its ticket type locks in that same order (all of
// them, before the refunds), or the two deadlock and Postgres aborts one: a 500. Each round
// is a fresh event; every request must get a spec answer (cancel 200; import 200 before the
// cancel or 409 event_cancelled after it; refund 201 or 409 invalid_order_state), and
// afterwards every ticket, comps included, is void, all inventory is back and the ledger
// nets to zero.
func TestEventCancelRacesCSVImports(t *testing.T) {
	base := baseURL(t)
	const rounds, paid, imports, refunds = 10, 9, 12, 2
	count := map[string]int{}
	for round := 0; round < rounds; round++ {
		w := ordNewWorld(t, base, map[string]any{"quantity": 100, "price_cents": 1000})
		names := []string{"General", "Second", "Third"}
		tts := []string{w.ttID,
			ordNewTT(t, base, w.owner, w.orgID, w.eventID, map[string]any{"name": names[1], "quantity": 100, "price_cents": 1000}),
			ordNewTT(t, base, w.owner, w.orgID, w.eventID, map[string]any{"name": names[2], "quantity": 100, "price_cents": 1000})}
		// paid orders spread over the ticket types, so the cancel meets them in an order that
		// has nothing to do with the ticket types' ids
		var refundOrders, refundTickets []string
		for i := 0; i < paid+refunds; i++ {
			_, _, tok := newUser(t, base)
			tw := w
			tw.ttID = tts[i%len(tts)]
			oid, _, tks := rfBuy(t, tw, tok, 1)
			if i >= paid {
				refundOrders, refundTickets = append(refundOrders, oid), append(refundTickets, tks[0].ID)
			}
		}
		rs, errs := ordParallel(1+imports+refunds, func(i int) (resp, error) {
			switch {
			case i == 0:
				time.Sleep(5 * time.Millisecond)
				return cxCancel(base, w.owner, w.orgID, w.eventID)
			case i <= imports:
				time.Sleep(time.Duration(i) * 4 * time.Millisecond)
				var csv strings.Builder
				csv.WriteString("email,name,ticket_type\n")
				for _, n := range names {
					fmt.Fprintf(&csv, "imp-%s-%d@example.com,Guest,%s\n", cxRand(), i, n)
				}
				return cxImport(w, csv.String())
			default:
				k := i - 1 - imports
				time.Sleep(time.Duration(k) * 10 * time.Millisecond)
				return rfRefund(base, w.owner, w.orgID, refundOrders[k], ordKey(), []string{refundTickets[k]})
			}
		})
		bad := false
		for i, r := range rs {
			if errs[i] != nil {
				t.Fatalf("round %d request %d: %v", round, i, errs[i])
			}
			kind := "refund"
			switch {
			case i == 0:
				kind = "cancel"
			case i <= imports:
				kind = "import"
			}
			key := kind + " " + strconv.Itoa(r.Status)
			if r.Status >= 400 {
				key += " " + r.errCode(t)
			}
			count[key]++
			switch key {
			case "cancel 200", "import 200", "import 409 event_cancelled", "refund 201", "refund 409 invalid_order_state":
			default:
				bad = true
				t.Errorf("round %d: %s: %s", round, key, r.Body)
			}
		}
		if bad {
			continue // the event may not be cancelled: nothing more to check this round
		}
		var voidCents int64
		for _, tk := range cxAttendees(t, w) {
			if tk["status"] != "void" {
				t.Fatalf("round %d: ticket %v is not void after cancel", round, tk)
			}
			voidCents += int64(tk["price_paid_cents"].(float64))
		}
		_, _, summary := rfLedger(t, base, w.owner, w.orgID, "")
		if s := rfSummary(summary); s != [3]int64{int64(paid+refunds) * 1000, voidCents, 0} {
			t.Fatalf("round %d: ledger summary %v, void tickets worth %d", round, s, voidCents)
		}
		cxAllBack(t, w)
	}
	t.Logf("%d rounds: %v", rounds, count)
}
