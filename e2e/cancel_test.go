package e2e

// Piece 8: cancelling an event (spec "Cancelling an event", Permissions "Cancel events |
// Owner | No | No"). Helpers are prefixed "cx" so they never clash with other pieces'
// helpers in this package. Orders are placed, paid, refunded and checked in through the API.

import (
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"strings"
	"testing"
	"time"
)

// cxCancel is POST /api/orgs/{org}/events/{event}/cancel. It never touches t.
func cxCancel(base, token, orgID, eventID string) (resp, error) {
	return ordSend("POST", base+"/api/orgs/"+orgID+"/events/"+eventID+"/cancel", token, "", nil)
}

// cxCancelOK cancels w's event as its owner and checks 200 {event} with status cancelled.
func cxCancelOK(t *testing.T, w ordWorld) map[string]any {
	t.Helper()
	r, err := cxCancel(w.base, w.owner, w.orgID, w.eventID)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != 200 {
		t.Fatalf("cancel: %d %s", r.Status, r.Body)
	}
	ev, ok := r.json(t)["event"].(map[string]any)
	if !ok || ev["id"] != w.eventID || ev["status"] != "cancelled" {
		t.Fatalf("cancel body: %s", r.Body)
	}
	return ev
}

// cxOrgDetail is the members' view of w's event: {event, ticket_types}.
func cxOrgDetail(t *testing.T, w ordWorld) map[string]any {
	t.Helper()
	return ordGet(t, w.base, "/api/orgs/"+w.orgID+"/events/"+w.eventID, w.owner)
}

// cxAllBack checks that every ticket type of w's event has its whole quantity back.
func cxAllBack(t *testing.T, w ordWorld) {
	t.Helper()
	for _, x := range cxOrgDetail(t, w)["ticket_types"].([]any) {
		tt := x.(map[string]any)
		if tt["remaining"] != tt["quantity"] {
			t.Fatalf("ticket type %s: remaining %v of %v after cancel", tt["name"], tt["remaining"], tt["quantity"])
		}
	}
}

// cxAttendees is every ticket of w's event (all statuses), from the attendee list.
func cxAttendees(t *testing.T, w ordWorld) []map[string]any {
	t.Helper()
	return items(t, do(t, "GET", w.base+"/api/orgs/"+w.orgID+"/events/"+w.eventID+"/attendees?limit=100", w.owner, nil))
}

// cxCheckIn is POST .../check-in {code} as the owner.
func cxCheckIn(t *testing.T, w ordWorld, code string) resp {
	t.Helper()
	return do(t, "POST", w.base+"/api/orgs/"+w.orgID+"/events/"+w.eventID+"/check-in", w.owner, map[string]any{"code": code})
}

// cxOrgOrders is every order of w's org (one event), from GET /api/orgs/{org}/orders.
func cxOrgOrders(t *testing.T, w ordWorld) []map[string]any {
	t.Helper()
	return items(t, do(t, "GET", w.base+"/api/orgs/"+w.orgID+"/orders?limit=100", w.owner, nil))
}

func cxRand() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// "Cancel events | Owner: Yes | Staff: No | Attendee: No". "A member forbidden from an action
// in their own org gets 403 forbidden. A non-member gets 404 for anything inside an org."
// "Editing, publishing or cancelling a cancelled event ... returns 409 event_cancelled."
// "Drafts ... can be cancelled." Order of errors: 401, 404, 403, then 409.
func TestEventCancelPermissionsAndTwice(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	_, staffEmail, staff := newUser(t, base)
	addMember(t, base, w.owner, w.orgID, staffEmail, "staff")
	_, _, stranger := newUser(t, base)
	other := ordNewWorld(t, base, nil)
	path := base + "/api/orgs/" + w.orgID + "/events/" + w.eventID + "/cancel"

	expectErr(t, do(t, "POST", path, "", nil), 401, "unauthenticated")
	expectErr(t, do(t, "POST", path, stranger, nil), 404, "not_found")
	expectErr(t, do(t, "POST", path, other.owner, nil), 404, "not_found")
	// the event under another org's path, by that org's owner: the event is not theirs
	expectErr(t, do(t, "POST", base+"/api/orgs/"+other.orgID+"/events/"+w.eventID+"/cancel", other.owner, nil), 404, "not_found")
	expectErr(t, do(t, "POST", base+"/api/orgs/"+w.orgID+"/events/evt_nope/cancel", w.owner, nil), 404, "not_found")
	expectErr(t, do(t, "POST", path, staff, nil), 403, "forbidden")
	if st := cxOrgDetail(t, w)["event"].(map[string]any)["status"]; st != "published" {
		t.Fatalf("staff's refused cancel changed the event: %v", st)
	}

	cxCancelOK(t, w)
	expectErr(t, do(t, "POST", path, w.owner, nil), 409, "event_cancelled")
	expectErr(t, do(t, "POST", path, staff, nil), 403, "forbidden") // 403 before 409
	expectErr(t, do(t, "POST", path, stranger, nil), 404, "not_found")
	if st := ordGet(t, base, "/api/orgs/"+w.orgID+"/events/"+w.eventID, staff)["event"].(map[string]any)["status"]; st != "cancelled" {
		t.Fatalf("staff sees status %v", st)
	}
	expectErr(t, do(t, "GET", base+"/api/events/"+w.eventID, "", nil), 404, "not_found")
	if st := cxOrgDetail(t, other)["event"].(map[string]any)["status"]; st != "published" {
		t.Fatalf("another org's event changed: %v", st)
	}

	// a draft, with no ticket types, can be cancelled
	draft := ordNewEvent(t, base, w.owner, w.orgID, nil)
	cxCancelOK(t, ordWorld{base: base, owner: w.owner, orgID: w.orgID, eventID: draft})
}

// "Cancelling an event voids every ticket that isn't already void (checked-in tickets
// included), refunds every one of them that was paid for (with ledger entries and
// order.refunded webhooks), cancels pending orders and clears the waitlist."
// "refunded_cents equals the total price of every ticket voided by a refund or an event
// cancellation." A mix: paid with one ticket checked in, pending, partly refunded, a free
// order, a comp ticket from CSV import, and a sold-out ticket type with a waitlist.
func TestEventCancelCascadeMixedTickets(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 20, "price_cents": 1000})
	free := ordNewTT(t, base, w.owner, w.orgID, w.eventID, map[string]any{"name": "Free", "price_cents": 0, "quantity": 5})
	tiny := ordNewTT(t, base, w.owner, w.orgID, w.eventID, map[string]any{"name": "Tiny", "price_cents": 500, "quantity": 1})
	_, _, b1 := newUser(t, base)
	_, _, b2 := newUser(t, base)
	_, _, b3 := newUser(t, base)
	_, _, b4 := newUser(t, base)
	_, _, b5 := newUser(t, base)
	_, _, waiter := newUser(t, base)

	paid, _, paidT := rfBuy(t, w, b1, 2)
	if r := cxCheckIn(t, w, paidT[0].Code); r.Status != 200 {
		t.Fatalf("check-in: %d %s", r.Status, r.Body)
	}
	pending := payPending(t, w, b2, 1)
	partly, _, partlyT := rfBuy(t, w, b3, 2)
	if _, o := rfRefundOK(t, w, partly, rfIDs(partlyT[0])); o["status"] != "partially_refunded" {
		t.Fatalf("partial refund: %v", o)
	}
	freeO, freeT := ordCreated(t, ordPost(t, base, b4, w.eventID, ordKey(), ordItems(free, 2)))
	if freeO["status"] != "paid" || len(freeT) != 2 {
		t.Fatalf("free order: %v %v", freeO, freeT)
	}
	tinyW := w
	tinyW.ttID = tiny
	tinyO, _, _ := rfBuy(t, tinyW, b5, 1)
	if r := do(t, "POST", base+wlPath(w.eventID, tiny, ""), waiter, nil); r.Status != 201 {
		t.Fatalf("join waitlist: %d %s", r.Status, r.Body)
	}
	imp := p10Upload(t, base+"/api/orgs/"+w.orgID+"/events/"+w.eventID+"/attendees/import", w.owner,
		[]byte("email,name,ticket_type\ncomp-"+cxRand()+"@example.com,Comp Guest,General\n"))
	if imp.Status != 200 || imp.json(t)["imported"] != 1.0 {
		t.Fatalf("import: %d %s", imp.Status, imp.Body)
	}
	if n := len(cxAttendees(t, w)); n != 8 {
		t.Fatalf("%d tickets before cancel, want 8", n)
	}

	cxCancelOK(t, w)

	for _, o := range []struct{ id, tok string }{{paid, b1}, {partly, b3}, {tinyO, b5}} {
		if st := rfOrderStatus(t, base, o.tok, o.id); st != "refunded" {
			t.Fatalf("paid order %s is %s after cancel, want refunded", o.id, st)
		}
	}
	if st := rfOrderStatus(t, base, b2, pending); st != "cancelled" {
		t.Fatalf("pending order is %s after cancel, want cancelled", st)
	}
	for _, tk := range rfTickets(t, base, b1, paid) {
		if tk.Status != "void" {
			t.Fatalf("checked-in order's ticket is %s, want void", tk.Status)
		}
	}
	// every ticket of the event is void: paid, checked in, refunded, free and comp
	var voidCents int64
	for _, tk := range cxAttendees(t, w) {
		if tk["status"] != "void" {
			t.Fatalf("ticket %v is not void after cancel", tk)
		}
		voidCents += int64(tk["price_paid_cents"].(float64))
	}
	if voidCents != 4500 {
		t.Fatalf("void tickets are worth %d, want 4500", voidCents)
	}
	// a free order is refunded like any paid order (decision): all its tickets are void
	if st := rfOrderStatus(t, base, b4, freeO["id"].(string)); st != "refunded" {
		t.Fatalf("free order is %s after cancel, want refunded", st)
	}

	entries, _, summary := rfLedger(t, base, w.owner, w.orgID, "")
	if s := rfSummary(summary); s != [3]int64{4500, voidCents, 0} {
		t.Fatalf("ledger summary %v, want gross 4500, refunded %d (every voided ticket's price), net 0", s, voidCents)
	}
	refunds := map[string]int64{}
	payments := 0
	for _, e := range entries {
		if e["type"] == "payment" {
			payments++
			continue
		}
		refunds[e["order_id"].(string)] += int64(e["amount_cents"].(float64))
	}
	// 3 payments; refunds: the partial one, then one per paid order at cancel (the free one for 0)
	if payments != 3 || len(entries) != 8 || refunds[paid] != 2000 || refunds[partly] != 2000 || refunds[tinyO] != 500 {
		t.Fatalf("ledger entries %v", entries)
	}

	// the waitlist is cleared and nobody is promoted into a cancelled event
	if got := items(t, do(t, "GET", base+"/api/me/orders", waiter, nil)); len(got) != 0 {
		t.Fatalf("waitlisted user has orders: %v", got)
	}
	expectErr(t, do(t, "GET", base+wlPath(w.eventID, tiny, "/me"), waiter, nil), 404, "not_found")
	cxAllBack(t, w)

	// what is dead stays dead
	expectErr(t, payPost(t, base, b2, pending, payCard(payGoodCard)), 409, "invalid_order_state")
	expectErr(t, cxCheckIn(t, w, paidT[1].Code), 409, "ticket_void")
	rfRefundErr(t, w, w.owner, paid, rfIDs(paidT[1]), 409, "invalid_order_state")
	expectErr(t, ordPost(t, base, b1, w.eventID, ordKey(), ordItems(w.ttID, 1)), 404, "not_found")
	expectErr(t, do(t, "POST", base+wlPath(w.eventID, w.ttID, ""), b2, nil), 404, "not_found")
}

// "Drafts and events that have already started can be cancelled." Orders can't be placed
// once an event starts, so the start moves into the past after the purchase (SQL).
func TestEventCancelStartedEvent(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"price_cents": 1200})
	_, _, buyer := newUser(t, base)
	oid, total, _ := rfBuy(t, w, buyer, 2)
	evSQL(t, `UPDATE events SET starts_at = now() - interval '1 hour' WHERE id = $1`, w.eventID)

	cxCancelOK(t, w)
	if st := rfOrderStatus(t, base, buyer, oid); st != "refunded" {
		t.Fatalf("order %s, want refunded", st)
	}
	if _, _, s := rfLedger(t, base, w.owner, w.orgID, ""); rfSummary(s) != [3]int64{total, total, 0} {
		t.Fatalf("ledger summary %v", s)
	}
}

// "Each refund writes one refund ledger entry and fires order.refunded" (one per refunded
// order) and "It then fires event.cancelled": event.cancelled is the last event the cancel
// emits, with the cancelled event as data. Nobody is promoted, so no waitlist.promoted.
// Read from the webhook outbox (one row per logical event per subscribed webhook).
func TestEventCancelWebhooks(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 3})
	hook := "wh_cx" + cxRand()
	evSQL(t, `INSERT INTO webhooks (id, org_id, url, events, secret) VALUES ($1, $2, 'http://receiver.invalid/cx',
		ARRAY['order.refunded', 'waitlist.promoted', 'event.cancelled'], 'cx-test-secret')`, hook, w.orgID)
	_, _, b1 := newUser(t, base)
	_, _, b2 := newUser(t, base)
	_, _, b3 := newUser(t, base)
	_, _, waiter := newUser(t, base)
	o1, _, _ := rfBuy(t, w, b1, 1)
	o2, _, _ := rfBuy(t, w, b2, 1)
	payPending(t, w, b3, 1)
	if r := do(t, "POST", base+wlPath(w.eventID, w.ttID, ""), waiter, nil); r.Status != 201 {
		t.Fatalf("join waitlist: %d %s", r.Status, r.Body)
	}

	cxCancelOK(t, w)

	types := evSQL(t, `SELECT string_agg(type, ' ' ORDER BY seq) FROM webhook_events WHERE webhook_id = $1`, hook)
	if types != "order.refunded order.refunded event.cancelled" {
		t.Fatalf("outbox %q, want two order.refunded then event.cancelled", types)
	}
	refunded := evSQL(t, `SELECT string_agg(convert_from(payload, 'UTF8')::json->'data'->'order'->>'id', ' '
		ORDER BY convert_from(payload, 'UTF8')::json->'data'->'order'->>'id' COLLATE "C") FROM webhook_events
		WHERE webhook_id = $1 AND type = 'order.refunded'`, hook)
	if want := min(o1, o2) + " " + max(o1, o2); refunded != want {
		t.Fatalf("order.refunded for %q, want %q", refunded, want)
	}
	ev := evSQL(t, `SELECT (convert_from(payload, 'UTF8')::json->'data'->'event'->>'id') || ' ' ||
		(convert_from(payload, 'UTF8')::json->'data'->'event'->>'status') FROM webhook_events
		WHERE webhook_id = $1 AND type = 'event.cancelled'`, hook)
	if ev != w.eventID+" cancelled" {
		t.Fatalf("event.cancelled data %q", ev)
	}
}

// A cancel racing pays, new orders, refunds and other cancels on the same event: exactly
// one cancel wins; a pay either finished first (its order is then refunded) or gets 409; an
// order is either placed first (then cancelled) or gets 404; afterwards no order is paid or
// pending, every ticket is void, all inventory is back and the ledger nets to zero with
// refunded_cents equal to every ticket price voided.
func TestEventCancelRacesPaysOrdersAndRefunds(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 200, "price_cents": 1000, "max_per_order": 3})
	const pays, creates, refunds, cancels = 20, 10, 5, 5
	payToks, payOrders := make([]string, pays), make([]string, pays)
	for i := range payToks {
		_, _, payToks[i] = newUser(t, base)
		payOrders[i] = payPending(t, w, payToks[i], 1+i%3)
	}
	createToks := make([]string, creates)
	for i := range createToks {
		_, _, createToks[i] = newUser(t, base)
	}
	refundOrders, refundTickets := make([]string, refunds), make([]string, refunds)
	for i := range refundOrders {
		_, _, tok := newUser(t, base)
		var tks []rfTicket
		refundOrders[i], _, tks = rfBuy(t, w, tok, 2)
		refundTickets[i] = tks[0].ID
	}

	// requests are spread over ~90 ms and the cancels fire early in that, so some
	// pays, orders and refunds land before the cancel and some after
	n := pays + creates + refunds + cancels
	rs, errs := ordParallel(n, func(i int) (resp, error) {
		if i >= pays && i < pays+cancels {
			time.Sleep(20 * time.Millisecond)
		} else {
			time.Sleep(time.Duration(i%10) * 10 * time.Millisecond)
		}
		switch {
		case i < pays:
			return ordSend("POST", base+"/api/orders/"+payOrders[i]+"/pay", payToks[i], "", payCard(payGoodCard))
		case i < pays+cancels:
			return cxCancel(base, w.owner, w.orgID, w.eventID)
		case i < pays+cancels+creates:
			k := i - pays - cancels
			return ordSend("POST", base+"/api/events/"+w.eventID+"/orders", createToks[k], ordKey(), ordItems(w.ttID, 2))
		default:
			k := i - pays - cancels - creates
			return rfRefund(base, w.owner, w.orgID, refundOrders[k], ordKey(), []string{refundTickets[k]})
		}
	})
	count := map[string]int{}
	paidByPay := map[string]bool{}
	for i, r := range rs {
		if errs[i] != nil {
			t.Fatalf("request %d: %v", i, errs[i])
		}
		kind := "pay"
		switch {
		case i < pays:
		case i < pays+cancels:
			kind = "cancel"
		case i < pays+cancels+creates:
			kind = "create"
		default:
			kind = "refund"
		}
		code := ""
		if r.Status >= 400 {
			code = r.errCode(t)
		}
		key := strings.TrimSpace(kind + " " + strconv.Itoa(r.Status) + " " + code)
		count[key]++
		if kind == "pay" && r.Status == 200 {
			paidByPay[payOrders[i]] = true
		}
	}
	t.Logf("results: %v", count)
	want := map[string]bool{"pay 200": true, "pay 409 invalid_order_state": true, "cancel 200": true,
		"cancel 409 event_cancelled": true, "create 201": true, "create 404 not_found": true,
		"refund 201": true, "refund 409 invalid_order_state": true}
	for k := range count {
		if !want[k] {
			t.Fatalf("unexpected result %q (all: %v)", k, count)
		}
	}
	if count["cancel 200"] != 1 || count["cancel 409 event_cancelled"] != cancels-1 {
		t.Fatalf("cancels: %v, want exactly one 200", count)
	}

	orders := cxOrgOrders(t, w)
	if len(orders) != pays+refunds+count["create 201"] {
		t.Fatalf("%d orders, want %d", len(orders), pays+refunds+count["create 201"])
	}
	var everPaid int64
	for _, o := range orders {
		id, st := o["id"].(string), o["status"].(string)
		switch st {
		case "refunded":
			everPaid += int64(o["total_cents"].(float64))
		case "cancelled":
			if paidByPay[id] {
				t.Fatalf("order %s was paid (200) but is cancelled", id)
			}
		default:
			t.Fatalf("order %s is %s after the event was cancelled", id, st)
		}
	}
	var voidCents int64
	for _, tk := range cxAttendees(t, w) {
		if tk["status"] != "void" {
			t.Fatalf("ticket %v is not void after cancel", tk)
		}
		voidCents += int64(tk["price_paid_cents"].(float64))
	}
	_, _, summary := rfLedger(t, base, w.owner, w.orgID, "")
	if s := rfSummary(summary); s != [3]int64{everPaid, voidCents, 0} || everPaid != voidCents {
		t.Fatalf("ledger summary %v; orders ever paid total %d; void tickets worth %d", s, everPaid, voidCents)
	}
	cxAllBack(t, w)
}
