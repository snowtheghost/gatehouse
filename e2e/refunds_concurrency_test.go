package e2e

// Piece 6 under concurrency: the ledger balances after a storm of buys and refunds, the
// same ticket refunded under many keys at once refunds once, the same key at once refunds
// once.

import (
	"bytes"
	"encoding/json"
	"testing"
)

// "At any moment, gross_cents equals the total of every order that was ever paid, whatever
// its status now, and refunded_cents equals the total price of every ticket voided by a
// refund or an event cancellation. The tests check this after concurrent buying and
// refunding."
func TestLedgerBalancesAfterBuyAndRefundStorm(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"price_cents": 1000, "quantity": 500})
	_, _, buyer := newUser(t, base)
	const n = 10
	var gross int64
	type paid struct {
		id string
		ts []rfTicket
	}
	var before []paid
	for i := 0; i < n; i++ {
		id, total, ts := rfBuy(t, w, buyer, 4)
		gross += total
		before = append(before, paid{id, ts})
	}

	// 50 requests at once: per paid order, ticket 0 under two keys and tickets 1+2 twice
	// under one key (40); and 10 new orders, each created then paid (pay route if it exists).
	sameKey := make([]string, n)
	for i := range sameKey {
		sameKey[i] = ordKey()
	}
	newOrders := make([]string, n)
	newTotals := make([]int64, n)
	payRoute := make([]bool, n)
	rs, errs := ordParallel(5*n, func(i int) (resp, error) {
		o := before[i%n]
		switch i / n {
		case 0, 1:
			return rfRefund(base, w.owner, w.orgID, o.id, ordKey(), rfIDs(o.ts[0]))
		case 2, 3:
			return rfRefund(base, w.owner, w.orgID, o.id, sameKey[i%n], rfIDs(o.ts[1], o.ts[2]))
		}
		r, err := ordSend("POST", base+"/api/events/"+w.eventID+"/orders", buyer, ordKey(), ordItems(w.ttID, 1+i%3))
		if err != nil || r.Status != 201 {
			return r, err
		}
		var m struct {
			Order struct {
				ID         string `json:"id"`
				TotalCents int64  `json:"total_cents"`
			} `json:"order"`
		}
		if err := json.Unmarshal(r.Body, &m); err != nil {
			return r, err
		}
		newOrders[i%n], newTotals[i%n] = m.Order.ID, m.Order.TotalCents
		payRoute[i%n], err = rfPayRoute(base, buyer, m.Order.ID)
		return r, err
	})
	for i, err := range errs {
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	for i := 0; i < n; i++ {
		if !payRoute[i] {
			rfPaySQL(t, newOrders[i])
		}
		gross += newTotals[i]
	}

	refundIDs := map[string]int64{} // distinct refunds that succeeded -> amount
	for i := 0; i < n; i++ {
		a, b := rs[i], rs[n+i]
		if a.Status == 409 {
			a, b = b, a
		}
		if a.Status != 201 || b.Status != 409 || b.errCode(t) != "already_refunded" {
			t.Fatalf("ticket 0 of order %d under two keys: %d %s / %d %s", i, a.Status, a.Body, b.Status, b.Body)
		}
		c, d := rs[2*n+i], rs[3*n+i]
		if c.Status != 201 || d.Status != 201 || !bytes.Equal(c.Body, d.Body) {
			t.Fatalf("tickets 1+2 of order %d under one key: %d %s / %d %s", i, c.Status, c.Body, d.Status, d.Body)
		}
		for _, r := range []resp{a, c} {
			ref := r.json(t)["refund"].(map[string]any)
			refundIDs[ref["id"].(string)] = int64(ref["amount_cents"].(float64))
		}
		if rs[4*n+i].Status != 201 {
			t.Fatalf("new order %d: %d %s", i, rs[4*n+i].Status, rs[4*n+i].Body)
		}
	}
	var refunded int64
	for _, a := range refundIDs {
		refunded += a
	}

	// What the tickets say: every voided ticket's price, every order's status.
	var voided int64
	for _, o := range before {
		ts := rfTickets(t, base, buyer, o.id)
		for _, x := range ts {
			if x.Status == "void" {
				voided += x.Price
			}
		}
		if ts[3].Status != "valid" || rfOrderStatus(t, base, buyer, o.id) != "partially_refunded" {
			t.Fatalf("order %s: %+v", o.id, ts)
		}
	}
	if len(refundIDs) != 2*n || refunded != voided || refunded != int64(n*3000) {
		t.Fatalf("%d refunds for %d, voided %d, want %d refunds for %d", len(refundIDs), refunded, voided, 2*n, n*3000)
	}

	// The summary, the same on every page, equals those sums and the entries listed.
	want := [3]int64{gross, refunded, gross - refunded}
	var listed [2]int64
	entries, payments, refunds := 0, 0, 0
	for q := "?limit=7"; ; {
		items, next, s := rfLedger(t, base, w.owner, w.orgID, q)
		if rfSummary(s) != want {
			t.Fatalf("summary %v, want %v (gross = every order paid, refunded = every ticket voided)", s, want)
		}
		for _, it := range items {
			entries++
			if it["type"] == "payment" {
				payments++
				listed[0] += int64(it["amount_cents"].(float64))
			} else {
				refunds++
				listed[1] += int64(it["amount_cents"].(float64))
			}
		}
		if next == "" {
			break
		}
		q = "?limit=7&cursor=" + next
	}
	if payments != 2*n || refunds != 2*n || listed != [2]int64{gross, refunded} {
		t.Fatalf("listed %d payments, %d refunds, sums %v; want %d, %d, %v", payments, refunds, listed, 2*n, 2*n, [2]int64{gross, refunded})
	}
	t.Logf("storm: %d entries, gross %d, refunded %d, net %d", entries, gross, refunded, gross-refunded)
}

// "A ticket that is already void returns 409 already_refunded." The same ticket refunded
// under 20 keys at once: exactly one refund (the ticket rows are locked).
func TestRefundSameTicketManyKeysAtOnce(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"price_cents": 1500})
	_, _, buyer := newUser(t, base)
	orderID, _, ts := rfBuy(t, w, buyer, 2)
	const n = 20
	rs, errs := ordParallel(n, func(int) (resp, error) {
		return rfRefund(base, w.owner, w.orgID, orderID, ordKey(), rfIDs(ts[0]))
	})
	won := 0
	for i, r := range rs {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		switch {
		case r.Status == 201:
			won++
		case r.Status == 409 && r.errCode(t) == "already_refunded":
		default:
			t.Fatalf("refund %d: %d %s", i, r.Status, r.Body)
		}
	}
	entries := ordSQLInt(t, `SELECT count(*) FROM ledger WHERE order_id = $1 AND type = 'refund'`, orderID)
	if _, _, s := rfLedger(t, base, w.owner, w.orgID, ""); won != 1 || entries != 1 || rfSummary(s) != [3]int64{3000, 1500, 1500} {
		t.Fatalf("%d of %d won, %d refund entries, summary %v", won, n, entries, s)
	}
	t.Logf("same ticket, %d keys at once: 1 refund, %d already_refunded", n, n-1)
}

// "Refunds are idempotent in the same way as orders": the same key 20 times at once makes
// one refund, and every response is the original one.
func TestRefundSameKeyAtOnce(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"price_cents": 800})
	_, _, buyer := newUser(t, base)
	orderID, _, ts := rfBuy(t, w, buyer, 3)
	key := ordKey()
	const n = 20
	rs, errs := ordParallel(n, func(int) (resp, error) {
		return rfRefund(base, w.owner, w.orgID, orderID, key, rfIDs(ts[0], ts[1]))
	})
	for i, r := range rs {
		if errs[i] != nil || r.Status != 201 || !bytes.Equal(r.Body, rs[0].Body) {
			t.Fatalf("response %d: %v %d %s (first: %s)", i, errs[i], r.Status, r.Body, rs[0].Body)
		}
	}
	entries := ordSQLInt(t, `SELECT count(*) FROM ledger WHERE order_id = $1 AND type = 'refund'`, orderID)
	if _, _, s := rfLedger(t, base, w.owner, w.orgID, ""); entries != 1 || rfSummary(s) != [3]int64{2400, 1600, 800} {
		t.Fatalf("%d refund entries, summary %v", entries, s)
	}
	t.Logf("same key %d times at once: one refund", n)
}
