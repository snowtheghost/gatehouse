package e2e

// Piece 6: refunds and the ledger view (spec "Refunds" and "Ledger").

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// "A refund covers specific tickets. The amount is the sum of those tickets' prices.
// Refunded tickets become void, and their inventory is released. The order becomes refunded
// when all its tickets are void, otherwise partially_refunded."
func TestRefundPartialThenFull(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"price_cents": 1000, "quantity": 5})
	_, _, buyer := newUser(t, base)
	orderID, _, ts := rfBuy(t, w, buyer, 3)
	if ordRemaining(t, base, w.eventID, w.ttID) != 2 {
		t.Fatal("bought 3 of 5")
	}

	refund, order := rfRefundOK(t, w, orderID, rfIDs(ts[0]))
	if order["status"] != "partially_refunded" || order["id"] != orderID {
		t.Fatalf("order after partial refund: %v", order)
	}
	if refund["amount_cents"] != float64(1000) || refund["order_id"] != orderID || refund["id"] == "" {
		t.Fatalf("refund: %v", refund)
	}
	if got := ordRemaining(t, base, w.eventID, w.ttID); got != 3 {
		t.Fatalf("remaining after refunding 1: %d, want 3", got)
	}
	got := rfTickets(t, base, buyer, orderID)
	if got[0].Status != "void" || got[1].Status != "valid" || got[2].Status != "valid" {
		t.Fatalf("ticket statuses: %+v", got)
	}

	refund, order = rfRefundOK(t, w, orderID, rfIDs(ts[2], ts[1])) // any order of ids
	if order["status"] != "refunded" || refund["amount_cents"] != float64(2000) {
		t.Fatalf("full refund: %v %v", refund, order)
	}
	if got := ordRemaining(t, base, w.eventID, w.ttID); got != 5 {
		t.Fatalf("remaining after refunding all: %d, want 5", got)
	}
	if s := rfOrderStatus(t, base, buyer, orderID); s != "refunded" {
		t.Fatalf("GET order: %s", s)
	}

	items, next, summary := rfLedger(t, base, w.owner, w.orgID, "")
	var types []string
	var amounts []float64
	for _, it := range items {
		types = append(types, it["type"].(string))
		amounts = append(amounts, it["amount_cents"].(float64))
		if it["order_id"] != orderID || it["id"] == "" || !strings.HasSuffix(it["created_at"].(string), "Z") {
			t.Fatalf("ledger entry: %v", it)
		}
	}
	if strings.Join(types, ",") != "payment,refund,refund" || amounts[0] != 3000 || amounts[1] != 1000 || amounts[2] != 2000 {
		t.Fatalf("ledger: %v %v", types, amounts)
	}
	if next != "" || rfSummary(summary) != [3]int64{3000, 3000, 0} {
		t.Fatalf("next %q summary %v", next, summary)
	}

	// "Only orders that are paid or partially_refunded can be refunded."
	rfRefundErr(t, w, w.owner, orderID, rfIDs(ts[0]), 409, "invalid_order_state")
}

// "A ticket from another order returns 400. A ticket that is already void returns 409
// already_refunded. ... If any ticket fails, nothing is refunded."
func TestRefundErrorsRefundNothing(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"price_cents": 1000, "quantity": 10})
	_, _, buyer := newUser(t, base)
	o1, _, t1 := rfBuy(t, w, buyer, 2)
	_, _, t2 := rfBuy(t, w, buyer, 1)

	rfRefundErr(t, w, w.owner, o1, rfIDs(t1[0], t2[0]), 400, "validation_error") // t2 is another order's
	rfRefundErr(t, w, w.owner, o1, []string{}, 400, "validation_error")
	rfRefundErr(t, w, w.owner, o1, []string{"nope"}, 400, "validation_error")
	path := base + "/api/orgs/" + w.orgID + "/orders/" + o1 + "/refunds"
	for _, key := range []string{"", strings.Repeat("k", 256), "k\u00e9y"} {
		r, err := ordSend("POST", path, w.owner, key, map[string]any{"ticket_ids": rfIDs(t1[0])})
		if err != nil {
			t.Fatal(err)
		}
		expectErr(t, r, 400, "validation_error")
	}
	for _, body := range []string{`{`, `{"ticket_ids": "x"}`, `{"ticket_ids": [1]}`, `{"ticket_ids": [], "extra": 1}`, `[]`} {
		r, err := ordSend("POST", path, w.owner, ordKey(), body)
		if err != nil {
			t.Fatal(err)
		}
		expectErr(t, r, 400, "validation_error")
	}

	rfRefundOK(t, w, o1, rfIDs(t1[0]))
	rfRefundErr(t, w, w.owner, o1, rfIDs(t1[0], t1[1]), 409, "already_refunded")
	if got := rfTickets(t, base, buyer, o1); got[0].Status != "void" || got[1].Status != "valid" {
		t.Fatalf("t1[1] must stay valid: %+v", got)
	}
	if _, _, s := rfLedger(t, base, w.owner, w.orgID, ""); rfSummary(s) != [3]int64{3000, 1000, 2000} {
		t.Fatalf("summary: %v", s)
	}
}

// "A checked-in ticket returns 409 ticket_checked_in. If any ticket fails, nothing is refunded."
func TestRefundCheckedInTicket(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"price_cents": 1000})
	_, _, buyer := newUser(t, base)
	orderID, _, ts := rfBuy(t, w, buyer, 2)
	r := do(t, "POST", base+"/api/orgs/"+w.orgID+"/events/"+w.eventID+"/check-in", w.owner, map[string]any{"code": ts[0].Code})
	if r.Status != 200 {
		t.Fatalf("check-in: %d %s", r.Status, r.Body)
	}
	rfRefundErr(t, w, w.owner, orderID, rfIDs(ts[1], ts[0]), 409, "ticket_checked_in")
	if got := rfTickets(t, base, buyer, orderID); got[1].Status != "valid" {
		t.Fatalf("nothing refunded: %+v", got)
	}
	if _, _, s := rfLedger(t, base, w.owner, w.orgID, ""); rfSummary(s) != [3]int64{2000, 0, 2000} {
		t.Fatalf("summary: %v", s)
	}
}

// "Only orders that are paid or partially_refunded can be refunded. Others return 409
// invalid_order_state." A pending order has no tickets; its state answers first.
func TestRefundPendingOrder(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	_, _, buyer := newUser(t, base)
	o, _ := ordCreated(t, ordPost(t, base, buyer, w.eventID, ordKey(), ordItems(w.ttID, 1)))
	rfRefundErr(t, w, w.owner, o["id"].(string), []string{"x"}, 409, "invalid_order_state")
}

// "Refunds are idempotent in the same way as orders: the same key never refunds twice."
func TestRefundIdempotent(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"price_cents": 700})
	_, _, buyer := newUser(t, base)
	orderID, _, ts := rfBuy(t, w, buyer, 3)
	key := ordKey()
	a, _ := rfRefund(base, w.owner, w.orgID, orderID, key, rfIDs(ts[0], ts[1]))
	b, _ := rfRefund(base, w.owner, w.orgID, orderID, key, rfIDs(ts[1], ts[0], ts[1])) // same request: order and repeats don't matter
	if a.Status != 201 || b.Status != 201 || !bytes.Equal(a.Body, b.Body) {
		t.Fatalf("replay: %d %s / %d %s", a.Status, a.Body, b.Status, b.Body)
	}
	if _, _, s := rfLedger(t, base, w.owner, w.orgID, ""); rfSummary(s) != [3]int64{2100, 1400, 700} {
		t.Fatalf("refunded twice? %v", s)
	}
	c, _ := rfRefund(base, w.owner, w.orgID, orderID, key, rfIDs(ts[2]))
	expectErr(t, c, 409, "idempotency_conflict")
	// A failed request doesn't use up its key.
	k2 := ordKey()
	d, _ := rfRefund(base, w.owner, w.orgID, orderID, k2, rfIDs(ts[0]))
	expectErr(t, d, 409, "already_refunded")
	e, _ := rfRefund(base, w.owner, w.orgID, orderID, k2, rfIDs(ts[2]))
	if e.Status != 201 || e.json(t)["order"].(map[string]any)["status"] != "refunded" {
		t.Fatalf("key after a failure: %d %s", e.Status, e.Body)
	}
}

// "When a request has several problems, return the first that applies in this order: 401,
// 404, 403, 400, then 409." "A ticket from another order returns 400." "Refunds are
// idempotent in the same way as orders": a ticket list that is not this order's is 400 under
// a key already used, as with a fresh key (and as orders answer); the key's 409 is for a
// valid request only, and a replay still returns the stored response.
func TestRefundInvalidTicketsBeforeKeyConflict(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"price_cents": 700, "quantity": 10})
	_, _, buyer := newUser(t, base)
	orderID, _, ts := rfBuy(t, w, buyer, 3)
	_, _, other := rfBuy(t, w, buyer, 1)
	key := ordKey()
	a, err := rfRefund(base, w.owner, w.orgID, orderID, key, rfIDs(ts[0]))
	if err != nil || a.Status != 201 {
		t.Fatalf("first refund: %v %d %s", err, a.Status, a.Body)
	}
	for _, ids := range [][]string{{}, {"tkt_nope"}, rfIDs(ts[1], other[0])} {
		r, err := rfRefund(base, w.owner, w.orgID, orderID, key, ids)
		if err != nil {
			t.Fatal(err)
		}
		expectErr(t, r, 400, "validation_error")
	}
	b, _ := rfRefund(base, w.owner, w.orgID, orderID, key, rfIDs(ts[0]))
	if b.Status != 201 || !bytes.Equal(a.Body, b.Body) {
		t.Fatalf("replay: %d %s / %d %s", a.Status, a.Body, b.Status, b.Body)
	}
	c, _ := rfRefund(base, w.owner, w.orgID, orderID, key, rfIDs(ts[1]))
	expectErr(t, c, 409, "idempotency_conflict")
	// The refund that empties the order replays too, though the order is refunded now (D43).
	k2 := ordKey()
	d, _ := rfRefund(base, w.owner, w.orgID, orderID, k2, rfIDs(ts[1], ts[2]))
	e, _ := rfRefund(base, w.owner, w.orgID, orderID, k2, rfIDs(ts[2], ts[1]))
	if d.Status != 201 || e.Status != 201 || !bytes.Equal(d.Body, e.Body) {
		t.Fatalf("replay after the last ticket: %d %s / %d %s", d.Status, d.Body, e.Status, e.Body)
	}
	if _, _, s := rfLedger(t, base, w.owner, w.orgID, ""); rfSummary(s) != [3]int64{2800, 2100, 700} {
		t.Fatalf("summary: %v", s)
	}
}

// Permissions: "Issue refunds, view the ledger: Owner only". Staff 403, non-member 404,
// cross-tenant 404, 401 first.
func TestRefundAndLedgerPermissions(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"price_cents": 500})
	_, staffEmail, staff := newUser(t, base)
	addMember(t, base, w.owner, w.orgID, staffEmail, "staff")
	_, _, buyer := newUser(t, base)
	orderID, _, ts := rfBuy(t, w, buyer, 1)
	other := ordNewWorld(t, base, map[string]any{"price_cents": 500})
	otherOrder, _, otherTs := rfBuy(t, other, buyer, 1)

	rfRefundErr(t, w, "", orderID, rfIDs(ts[0]), 401, "unauthenticated")
	rfRefundErr(t, w, staff, orderID, rfIDs(ts[0]), 403, "forbidden")
	rfRefundErr(t, w, staff, "ord_nope", rfIDs(ts[0]), 404, "not_found") // 404 before 403
	rfRefundErr(t, w, buyer, orderID, rfIDs(ts[0]), 404, "not_found")
	rfRefundErr(t, w, w.owner, otherOrder, rfIDs(otherTs[0]), 404, "not_found") // B's order under A's org
	rfRefundErr(t, w, w.owner, "ord_nope", rfIDs(ts[0]), 404, "not_found")
	rfRefundErr(t, other, w.owner, otherOrder, rfIDs(otherTs[0]), 404, "not_found") // not a member of B
	if s := rfOrderStatus(t, base, buyer, otherOrder); s != "paid" {
		t.Fatalf("other org's order touched: %s", s)
	}
	if s := rfOrderStatus(t, base, buyer, orderID); s != "paid" {
		t.Fatalf("order touched: %s", s)
	}

	ledger := base + "/api/orgs/" + w.orgID + "/ledger"
	expectErr(t, do(t, "GET", ledger, "", nil), 401, "unauthenticated")
	expectErr(t, do(t, "GET", ledger, staff, nil), 403, "forbidden")
	expectErr(t, do(t, "GET", ledger, buyer, nil), 404, "not_found")
	expectErr(t, do(t, "GET", base+"/api/orgs/"+other.orgID+"/ledger", w.owner, nil), 404, "not_found")
}

// "Refunded tickets become void, and their inventory is released." Released inventory goes
// to the waitlist first.
func TestRefundReleasesToWaitlist(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"price_cents": 500, "quantity": 2})
	_, _, buyer := newUser(t, base)
	orderID, _, ts := rfBuy(t, w, buyer, 2)
	var waiting []string
	for i := 0; i < 2; i++ {
		_, _, tok := newUser(t, base)
		if r := do(t, "POST", base+"/api/events/"+w.eventID+"/ticket-types/"+w.ttID+"/waitlist", tok, nil); r.Status != 201 {
			t.Fatalf("join waitlist: %d %s", r.Status, r.Body)
		}
		waiting = append(waiting, tok)
	}
	rfRefundOK(t, w, orderID, rfIDs(ts[0]))
	mine := ordGet(t, base, "/api/me/orders", waiting[0])["items"].([]any)
	if len(mine) != 1 || mine[0].(map[string]any)["status"] != "pending" {
		t.Fatalf("first in line not promoted: %v", mine)
	}
	if n := len(ordGet(t, base, "/api/me/orders", waiting[1])["items"].([]any)); n != 0 {
		t.Fatalf("second in line got %d orders", n)
	}
	if got := ordRemaining(t, base, w.eventID, w.ttID); got != 0 {
		t.Fatalf("remaining %d: the unit went to the waitlist", got)
	}
}

// "Each refund writes one refund ledger entry and fires order.refunded."
func TestRefundFiresOrderRefunded(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"price_cents": 900})
	hook := "wh_" + strings.TrimPrefix(ordKey(), "key-")
	evSQL(t, `INSERT INTO webhooks (id, org_id, url, events, secret) VALUES ($1, $2, 'http://example.com/h', ARRAY['order.refunded'], 's')`, hook, w.orgID)
	_, _, buyer := newUser(t, base)
	orderID, _, ts := rfBuy(t, w, buyer, 2)
	refund, _ := rfRefundOK(t, w, orderID, rfIDs(ts[1]))
	payload := evSQL(t, `SELECT convert_from(payload, 'UTF8') FROM webhook_events WHERE webhook_id = $1 AND type = 'order.refunded'`, hook)
	var p struct {
		Type string
		Data struct {
			Order  map[string]any
			Refund map[string]any
		}
	}
	if err := json.Unmarshal([]byte(payload), &p); err != nil {
		t.Fatalf("one order.refunded payload expected: %q", payload)
	}
	if p.Type != "order.refunded" || p.Data.Order["id"] != orderID || p.Data.Order["status"] != "partially_refunded" ||
		p.Data.Refund["id"] != refund["id"] || strings.Contains(payload, ts[0].Code) {
		t.Fatalf("payload: %s", payload)
	}
	if n := ordSQLInt(t, `SELECT count(*) FROM ledger WHERE order_id = $1 AND type = 'refund'`, orderID); n != 1 {
		t.Fatalf("%d refund entries", n)
	}
}

// "The ledger is a paginated list of entries, plus a summary that always covers the whole
// org, whatever page is returned." Oldest first.
func TestLedgerSummaryOnEveryPage(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"price_cents": 100, "quantity": 20})
	_, _, buyer := newUser(t, base)
	var orders []string
	for i := 1; i <= 3; i++ {
		id, _, _ := rfBuy(t, w, buyer, i)
		orders = append(orders, id)
	}
	items, next, s := rfLedger(t, base, w.owner, w.orgID, "?limit=2")
	if len(items) != 2 || next == "" || rfSummary(s) != [3]int64{600, 0, 600} {
		t.Fatalf("page 1: %v %q %v", items, next, s)
	}
	if items[0]["order_id"] != orders[0] || items[1]["order_id"] != orders[1] {
		t.Fatalf("not oldest first: %v", items)
	}
	items2, next2, s2 := rfLedger(t, base, w.owner, w.orgID, "?limit=2&cursor="+next)
	if len(items2) != 1 || next2 != "" || items2[0]["order_id"] != orders[2] || rfSummary(s2) != [3]int64{600, 0, 600} {
		t.Fatalf("page 2: %v %q %v", items2, next2, s2)
	}
	for _, q := range []string{"?limit=0", "?cursor=nope", "?limit=x"} {
		expectErr(t, do(t, "GET", base+"/api/orgs/"+w.orgID+"/ledger"+q, w.owner, nil), 400, "validation_error")
	}
	// An empty org: zero summary, empty list.
	empty := ordNewWorld(t, base, nil)
	if items, next, s := rfLedger(t, base, empty.owner, empty.orgID, ""); len(items) != 0 || next != "" || rfSummary(s) != [3]int64{} {
		t.Fatalf("empty org: %v %q %v", items, next, s)
	}
}
