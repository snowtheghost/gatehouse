package e2e

import (
	"strings"
	"testing"
)

// Piece 5: pay and cancel an order (spec "Mock payments", "Expiry and cancellation",
// "Tickets", Permissions "Pay or cancel an order | Their own only"). Helpers are prefixed
// "pay" so they never clash with other pieces' helpers in this package.

const (
	payGoodCard    = "4242424242424242"
	payDeclineCard = "4000000000000002"
)

func payPost(t *testing.T, base, token, orderID string, body any) resp {
	t.Helper()
	return do(t, "POST", base+"/api/orders/"+orderID+"/pay", token, body)
}

func payCancel(t *testing.T, base, token, orderID string) resp {
	t.Helper()
	return do(t, "POST", base+"/api/orders/"+orderID+"/cancel", token, nil)
}

func payCard(card any) map[string]any { return map[string]any{"card_number": card} }

// payPending creates a pending order for qty units of w's ticket type and returns its id.
func payPending(t *testing.T, w ordWorld, token string, qty int) string {
	t.Helper()
	o, _ := ordCreated(t, ordPost(t, w.base, token, w.eventID, ordKey(), ordItems(w.ttID, qty)))
	if o["status"] != "pending" {
		t.Fatalf("order not pending: %v", o)
	}
	return o["id"].(string)
}

// payOK checks a 200 and returns {order, tickets}.
func payOK(t *testing.T, r resp) (map[string]any, []any) {
	t.Helper()
	if r.Status != 200 {
		t.Fatalf("pay: %d %s", r.Status, r.Body)
	}
	m := r.json(t)
	o, ok := m["order"].(map[string]any)
	tickets, ok2 := m["tickets"].([]any)
	if !ok || !ok2 {
		t.Fatalf("not {order, tickets}: %s", r.Body)
	}
	return o, tickets
}

func payLedgerRows(t *testing.T, orderID string) int {
	t.Helper()
	return ordSQLInt(t, `SELECT count(*) FROM ledger WHERE order_id = $1`, orderID)
}

// "A successful payment writes one payment ledger entry for the order total and issues one
// ticket per unit bought." "Each ticket has a code with at least 128 bits of randomness."
// "A ticket's holder_email defaults to the buyer's email." "Orders may store card_last4."
func TestPayIssuesTicketsAndOneLedgerEntry(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 5, "price_cents": 1500})
	buyerID, buyerEmail, btok := newUser(t, base)
	oid := payPending(t, w, btok, 3)

	r := payPost(t, base, btok, oid, payCard(payGoodCard))
	o, tickets := payOK(t, r)
	if o["id"] != oid || o["status"] != "paid" || o["card_last4"] != "4242" || o["total_cents"] != 4500.0 || o["user_id"] != buyerID {
		t.Fatalf("order %v", o)
	}
	if strings.Contains(string(r.Body), payGoodCard) {
		t.Fatalf("full card number in the response: %s", r.Body)
	}
	if len(tickets) != 3 {
		t.Fatalf("tickets %d, want 3", len(tickets))
	}
	codes := map[string]bool{}
	for _, x := range tickets {
		tk := x.(map[string]any)
		code, _ := tk["code"].(string)
		if tk["status"] != "valid" || !strings.EqualFold(tk["holder_email"].(string), buyerEmail) ||
			tk["order_id"] != oid || tk["ticket_type_id"] != w.ttID || tk["event_id"] != w.eventID || len(code) < 26 {
			t.Fatalf("ticket %v", tk)
		}
		codes[code] = true
	}
	if len(codes) != 3 {
		t.Fatalf("codes not unique: %v", codes)
	}
	// held moved to sold: remaining is unchanged by paying
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 2 {
		t.Fatalf("remaining %d, want 2", n)
	}
	got := ordGet(t, base, "/api/orders/"+oid, btok)
	if got["order"].(map[string]any)["status"] != "paid" || len(got["tickets"].([]any)) != 3 {
		t.Fatalf("GET order %v", got)
	}
	if mine := items(t, do(t, "GET", base+"/api/me/tickets", btok, nil)); len(mine) != 3 {
		t.Fatalf("me/tickets %d", len(mine))
	}
	if n := payLedgerRows(t, oid); n != 1 {
		t.Fatalf("ledger rows %d, want 1", n)
	}
	if e := evSQL(t, `SELECT type || ' ' || amount_cents || ' ' || (org_id = $2) FROM ledger WHERE order_id = $1`, oid, w.orgID); e != "payment 4500 true" {
		t.Fatalf("ledger entry %q", e)
	}
	if n := ordSQLInt(t, `SELECT count(*) FROM orders WHERE id = $1 AND card_last4 = '4242' AND paid_at IS NOT NULL`, oid); n != 1 {
		t.Fatalf("stored card_last4/paid_at: %d", n)
	}

	// "Paying an order that is not pending returns 409 invalid_order_state. Paying twice must
	// never charge twice or issue tickets twice."
	expectErr(t, payPost(t, base, btok, oid, payCard(payGoodCard)), 409, "invalid_order_state")
	if n := payLedgerRows(t, oid); n != 1 {
		t.Fatalf("ledger rows after second pay %d", n)
	}
	if n := ordSQLInt(t, `SELECT count(*) FROM tickets WHERE order_id = $1`, oid); n != 3 {
		t.Fatalf("tickets after second pay %d", n)
	}
}

// "Card 4000000000000002 returns 402 payment_declined, and the order stays pending. Any
// other value returns 400 invalid_card."
func TestPayDeclinedAndInvalidCards(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 2})
	_, _, btok := newUser(t, base)
	oid := payPending(t, w, btok, 1)

	r := payPost(t, base, btok, oid, payCard(payDeclineCard))
	expectErr(t, r, 402, "payment_declined")
	if strings.Contains(string(r.Body), payDeclineCard) {
		t.Fatalf("card number echoed: %s", r.Body)
	}
	o := ordGet(t, base, "/api/orders/"+oid, btok)["order"].(map[string]any)
	if o["status"] != "pending" || o["card_last4"] != nil {
		t.Fatalf("after decline %v", o)
	}
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 1 {
		t.Fatalf("remaining %d, want 1 (still held)", n)
	}
	for _, bad := range []any{"1234", "4242424242424241", "", "4242 4242 4242 4242", " 4242424242424242",
		"42424242424242424", 4242424242424242, nil, true, []any{payGoodCard}, map[string]any{"n": payGoodCard}} {
		expectErr(t, payPost(t, base, btok, oid, payCard(bad)), 400, "invalid_card")
	}
	expectErr(t, payPost(t, base, btok, oid, map[string]any{}), 400, "invalid_card")
	expectErr(t, payPost(t, base, btok, oid, "{not json"), 400, "validation_error")
	if n := payLedgerRows(t, oid); n != 0 {
		t.Fatalf("ledger rows %d after failed payments", n)
	}
	o, tickets := payOK(t, payPost(t, base, btok, oid, payCard(payGoodCard)))
	if o["status"] != "paid" || len(tickets) != 1 {
		t.Fatalf("pay after decline: %v %v", o, tickets)
	}
}

// "Pay or cancel an order | Their own only" (owner, staff, attendee). "Owners and staff can
// see orders for their org's events, so paying or cancelling one that isn't theirs is a 403.
// For anyone else it is a 404." Order of errors: 401, 404, 403, 400, 409.
func TestPayCancelOnlyTheBuyer(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	_, staffEmail, stok := newUser(t, base)
	addMember(t, base, w.owner, w.orgID, staffEmail, "staff")
	_, _, btok := newUser(t, base)
	_, _, xtok := newUser(t, base)
	otherOwner := ordNewWorld(t, base, nil).owner
	oid := payPending(t, w, btok, 1)

	expectErr(t, payPost(t, base, "", oid, payCard(payGoodCard)), 401, "unauthenticated")
	expectErr(t, payCancel(t, base, "", oid), 401, "unauthenticated")
	for _, tok := range []string{w.owner, stok} {
		expectErr(t, payPost(t, base, tok, oid, payCard(payGoodCard)), 403, "forbidden")
		expectErr(t, payPost(t, base, tok, oid, payCard("junk")), 403, "forbidden") // 403 beats 400
		expectErr(t, payPost(t, base, tok, oid, "{not json"), 403, "forbidden")
		expectErr(t, payCancel(t, base, tok, oid), 403, "forbidden")
	}
	for _, tok := range []string{xtok, otherOwner} {
		expectErr(t, payPost(t, base, tok, oid, payCard(payGoodCard)), 404, "not_found")
		expectErr(t, payPost(t, base, tok, oid, "{not json"), 404, "not_found") // 404 beats 400
		expectErr(t, payCancel(t, base, tok, oid), 404, "not_found")
	}
	for _, id := range []string{"ord_doesnotexist", "NOPE"} {
		expectErr(t, payPost(t, base, btok, id, payCard(payGoodCard)), 404, "not_found")
		expectErr(t, payCancel(t, base, btok, id), 404, "not_found")
	}
	o := ordGet(t, base, "/api/orders/"+oid, btok)["order"].(map[string]any)
	if o["status"] != "pending" {
		t.Fatalf("someone else changed the order: %v", o)
	}
	// the buyer can, even when the buyer is also a member of the org
	payOK(t, payPost(t, base, btok, oid, payCard(payGoodCard)))
	own := payPending(t, w, stok, 1)
	payOK(t, payPost(t, base, stok, own, payCard(payGoodCard)))
}

// "Cancelling a pending order releases its inventory immediately. Cancelling an order that
// isn't pending returns 409 invalid_order_state."
func TestCancelReleasesInventory(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 4})
	_, _, btok := newUser(t, base)
	oid := payPending(t, w, btok, 3)
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 1 {
		t.Fatalf("remaining %d", n)
	}
	r := payCancel(t, base, btok, oid)
	if r.Status != 200 {
		t.Fatalf("cancel: %d %s", r.Status, r.Body)
	}
	m := r.json(t)
	if o, ok := m["order"].(map[string]any); !ok || o["status"] != "cancelled" || o["id"] != oid || len(m) != 1 {
		t.Fatalf("cancel body %s", r.Body)
	}
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 4 {
		t.Fatalf("remaining after cancel %d, want 4", n)
	}
	expectErr(t, payCancel(t, base, btok, oid), 409, "invalid_order_state")
	expectErr(t, payPost(t, base, btok, oid, payCard(payGoodCard)), 409, "invalid_order_state")
	if n := payLedgerRows(t, oid); n != 0 {
		t.Fatalf("ledger rows %d", n)
	}
}

// Paid orders (bought, or free and paid at creation) can't be cancelled.
func TestCancelPaidIsInvalidState(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	_, _, btok := newUser(t, base)
	oid := payPending(t, w, btok, 2)
	payOK(t, payPost(t, base, btok, oid, payCard(payGoodCard)))
	expectErr(t, payCancel(t, base, btok, oid), 409, "invalid_order_state")
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 8 {
		t.Fatalf("remaining %d, want 8", n)
	}

	free := ordNewWorld(t, base, map[string]any{"price_cents": 0})
	fo, _ := ordCreated(t, ordPost(t, base, btok, free.eventID, ordKey(), ordItems(free.ttID, 1)))
	expectErr(t, payCancel(t, base, btok, fo["id"].(string)), 409, "invalid_order_state")
	expectErr(t, payPost(t, base, btok, fo["id"].(string), payCard(payGoodCard)), 409, "invalid_order_state")
}

// "Released inventory goes to the waitlist first (see Waitlist)."
func TestCancelPromotesWaitlist(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 2})
	_, _, btok := newUser(t, base)
	_, _, wtok := newUser(t, base)
	oid := payPending(t, w, btok, 2)
	if r := do(t, "POST", base+"/api/events/"+w.eventID+"/ticket-types/"+w.ttID+"/waitlist", wtok, nil); r.Status != 201 {
		t.Fatalf("join waitlist: %d %s", r.Status, r.Body)
	}
	if r := payCancel(t, base, btok, oid); r.Status != 200 {
		t.Fatalf("cancel: %d %s", r.Status, r.Body)
	}
	got := items(t, do(t, "GET", base+"/api/me/orders", wtok, nil))
	if len(got) != 1 || got[0]["status"] != "pending" || got[0]["total_cents"] != 2500.0 {
		t.Fatalf("waiter's orders %v", got)
	}
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 1 {
		t.Fatalf("remaining %d, want 1 (one unit promoted, one back on sale)", n)
	}
	// the promoted order is paid like any other
	payOK(t, payPost(t, base, wtok, got[0]["id"].(string), payCard(payGoodCard)))
}

// "Paying or cancelling after expires_at returns 409 invalid_order_state, even if the order
// still shows pending a moment later."
func TestPayCancelAfterExpiresAt(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	_, _, btok := newUser(t, base)
	a := payPending(t, w, btok, 1)
	b := payPending(t, w, btok, 1)
	evSQL(t, `UPDATE orders SET expires_at = now() - interval '1 second' WHERE id IN ($1, $2)`, a, b)
	expectErr(t, payPost(t, base, btok, a, payCard(payGoodCard)), 409, "invalid_order_state")
	expectErr(t, payPost(t, base, btok, a, payCard(payDeclineCard)), 409, "invalid_order_state")
	expectErr(t, payCancel(t, base, btok, b), 409, "invalid_order_state")
	if n := payLedgerRows(t, a); n != 0 {
		t.Fatalf("ledger rows %d", n)
	}
}

// "Paying twice must never charge twice or issue tickets twice." 30 concurrent pays of one
// order: exactly one 200, the rest 409, one ledger entry, one set of tickets.
func TestPayConcurrentChargesOnce(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 50, "price_cents": 1234})
	_, _, btok := newUser(t, base)
	oid := payPending(t, w, btok, 2)
	const n = 30
	rs, errs := ordParallel(n, func(int) (resp, error) {
		return ordSend("POST", base+"/api/orders/"+oid+"/pay", btok, "", payCard(payGoodCard))
	})
	ok, conflict := 0, 0
	for i, r := range rs {
		switch {
		case errs[i] != nil:
			t.Fatalf("request %d: %v", i, errs[i])
		case r.Status == 200:
			ok++
		case r.Status == 409 && r.errCode(t) == "invalid_order_state":
			conflict++
		default:
			t.Fatalf("unexpected %d %s", r.Status, r.Body)
		}
	}
	t.Logf("%d concurrent pays: %d paid, %d invalid_order_state", n, ok, conflict)
	if ok != 1 || conflict != n-1 {
		t.Fatalf("%d paid, %d conflicts", ok, conflict)
	}
	if e := evSQL(t, `SELECT count(*) || ' ' || sum(amount_cents) FROM ledger WHERE order_id = $1`, oid); e != "1 2468" {
		t.Fatalf("ledger %q, want 1 entry of 2468", e)
	}
	if k := ordSQLInt(t, `SELECT count(*) FROM tickets WHERE order_id = $1`, oid); k != 2 {
		t.Fatalf("tickets %d, want 2", k)
	}
	if e := evSQL(t, `SELECT sold || ' ' || held FROM ticket_types WHERE id = $1`, w.ttID); e != "2 0" {
		t.Fatalf("sold held %q, want 2 0", e)
	}
}

// Pay and cancel racing on one order: exactly one of them wins, and the counters match it.
func TestPayAndCancelRaceOneWins(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 10})
	_, _, btok := newUser(t, base)
	oid := payPending(t, w, btok, 3)
	const n = 40
	rs, errs := ordParallel(n, func(i int) (resp, error) {
		if i%2 == 0 {
			return ordSend("POST", base+"/api/orders/"+oid+"/pay", btok, "", payCard(payGoodCard))
		}
		return ordSend("POST", base+"/api/orders/"+oid+"/cancel", btok, "", nil)
	})
	won := 0
	for i, r := range rs {
		if errs[i] != nil {
			t.Fatalf("request %d: %v", i, errs[i])
		}
		if r.Status == 200 {
			won++
		} else if r.Status != 409 || r.errCode(t) != "invalid_order_state" {
			t.Fatalf("unexpected %d %s", r.Status, r.Body)
		}
	}
	if won != 1 {
		t.Fatalf("%d winners", won)
	}
	st := ordGet(t, base, "/api/orders/"+oid, btok)["order"].(map[string]any)["status"]
	counters := evSQL(t, `SELECT sold || ' ' || held FROM ticket_types WHERE id = $1`, w.ttID)
	ledger := payLedgerRows(t, oid)
	t.Logf("winner: %v; sold held %s; ledger %d", st, counters, ledger)
	switch {
	case st == "paid" && counters == "3 0" && ledger == 1:
	case st == "cancelled" && counters == "0 0" && ledger == 0:
	default:
		t.Fatalf("status %v, sold held %q, ledger %d", st, counters, ledger)
	}
}

// order.paid fires once per payment, with the order and its tickets and never their codes
// ("Ticket codes are never sent in webhooks").
func TestPayEmitsOrderPaidWithoutCodes(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	hook := "wh_e2e" + strings.ToLower(ordKey()[4:])
	evSQL(t, `INSERT INTO webhooks (id, org_id, url, events, secret) VALUES ($1, $2, 'http://example.com/h', ARRAY['order.paid'], 's')`, hook, w.orgID)
	_, _, btok := newUser(t, base)
	oid := payPending(t, w, btok, 2)
	expectErr(t, payPost(t, base, btok, oid, payCard(payDeclineCard)), 402, "payment_declined")
	_, tickets := payOK(t, payPost(t, base, btok, oid, payCard(payGoodCard)))
	payload := evSQL(t, `SELECT convert_from(payload, 'UTF8') FROM webhook_events WHERE webhook_id = $1 AND type = 'order.paid'`, hook)
	if strings.Count(payload, `"type":"order.paid"`) != 1 || !strings.Contains(payload, oid) ||
		!strings.Contains(payload, tickets[0].(map[string]any)["id"].(string)) || strings.Contains(payload, `"code"`) ||
		strings.Contains(payload, payGoodCard) {
		t.Fatalf("outbox payload %s", payload)
	}
	for _, x := range tickets {
		if code := x.(map[string]any)["code"].(string); strings.Contains(payload, code) {
			t.Fatalf("ticket code in webhook: %s", payload)
		}
	}
}
