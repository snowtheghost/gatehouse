package e2e

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Piece 4: creating orders, idempotency, holds, expiry and the order read routes
// (spec "API: orders and payments").

// "POST /api/events/{eventId}/orders | Authenticated | items: [{ticket_type_id, quantity}],
// plus an Idempotency-Key header | 201 {order, tickets}"
// "A successful order holds its inventory for ORDER_HOLD_SECONDS and returns expires_at."
func TestOrderCreatePendingHoldsInventory(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 5, "price_cents": 2500})
	buyerID, _, btok := newUser(t, base)
	o, tickets := ordCreated(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(w.ttID, 2)))
	if o["status"] != "pending" || o["total_cents"] != 5000.0 || o["event_id"] != w.eventID || o["user_id"] != buyerID {
		t.Fatalf("order %v", o)
	}
	if id, _ := o["id"].(string); id == "" {
		t.Fatalf("id %v", o["id"])
	}
	if v, ok := o["card_last4"]; !ok || v != nil {
		t.Fatalf("card_last4 %v (present %v)", v, ok)
	}
	items := o["items"].([]any)
	if len(items) != 1 || fmt.Sprint(items[0]) != fmt.Sprint(map[string]any{"ticket_type_id": w.ttID, "quantity": 2.0, "unit_price_cents": 2500.0}) {
		t.Fatalf("items %v", items)
	}
	// "A successful payment ... issues one ticket per unit bought": none while pending.
	if len(tickets) != 0 {
		t.Fatalf("pending order has tickets: %v", tickets)
	}
	created, _ := time.Parse(time.RFC3339, o["created_at"].(string))
	exp, _ := time.Parse(time.RFC3339, o["expires_at"].(string))
	if !utcMillis.MatchString(o["expires_at"].(string)) || !utcMillis.MatchString(o["created_at"].(string)) {
		t.Fatalf("timestamps %v %v", o["created_at"], o["expires_at"])
	}
	if d := exp.Sub(created) - time.Duration(ordHoldSeconds())*time.Second; d < -5*time.Second || d > 5*time.Second {
		t.Fatalf("expires_at %v is not created_at %v + ORDER_HOLD_SECONDS", exp, created)
	}
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 3 {
		t.Fatalf("remaining %d, want 3", n)
	}
}

// "Orders are only allowed for published events. A draft, cancelled or unknown event returns 404."
// "When a request has several problems, return the first that applies in this order: 401, 404, 403, 400, then 409."
func TestOrderCreateNeedsAuthAndPublishedEvent(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	_, _, btok := newUser(t, base)
	body := ordItems(w.ttID, 1)
	expectErr(t, ordPost(t, base, "", w.eventID, ordKey(), body), 401, "unauthenticated")
	expectErr(t, ordPost(t, base, "", "evt_nope", "", "junk"), 401, "unauthenticated")
	for _, id := range []string{"evt_doesnotexist", "nope", "EVT"} {
		expectErr(t, ordPost(t, base, btok, id, ordKey(), body), 404, "not_found")
	}
	// 404 beats 400: unknown event with no key and a bad body
	expectErr(t, ordPost(t, base, btok, "evt_doesnotexist", "", "junk"), 404, "not_found")

	draft := ordNewEvent(t, base, w.owner, w.orgID, nil)
	dtt := ordNewTT(t, base, w.owner, w.orgID, draft, nil)
	expectErr(t, ordPost(t, base, btok, draft, ordKey(), ordItems(dtt, 1)), 404, "not_found")
	expectErr(t, ordPost(t, base, w.owner, draft, ordKey(), ordItems(dtt, 1)), 404, "not_found") // not even the owner

	ordSQL(t, `UPDATE events SET status = 'cancelled' WHERE id = $1`, w.eventID)
	expectErr(t, ordPost(t, base, btok, w.eventID, ordKey(), body), 404, "not_found")
}

// "A ticket type that doesn't belong to this event returns 400 validation_error."
// "Idempotency-Key is required, 1 to 255 printable ASCII characters, otherwise 400."
func TestOrderCreateValidation(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 1})
	other := ordNewWorld(t, base, nil)
	_, _, btok := newUser(t, base)
	tt := w.ttID
	bad := []any{
		ordItems(other.ttID, 1), ordItems("nope", 1), ordItems("", 1), ordItems(tt, 1, other.ttID, 1),
		map[string]any{"items": []any{}}, ordItems(tt, 0), ordItems(tt, -1), ordItems(tt, 1.5), ordItems(tt, "1"),
		map[string]any{"items": []any{map[string]any{"ticket_type_id": tt}}},
		map[string]any{"items": []any{map[string]any{"quantity": 1}}},
		map[string]any{"items": "x"}, map[string]any{"items": []any{1}}, map[string]any{"items": nil},
		map[string]any{}, map[string]any{"items": []any{map[string]any{"ticket_type_id": tt, "quantity": 1, "price_cents": 0}}},
		map[string]any{"items": []any{map[string]any{"ticket_type_id": tt, "quantity": 1}}, "status": "paid"},
		`{"items":`, `[]`, `null`, ``,
	}
	for i, b := range bad {
		r := ordPost(t, base, btok, w.eventID, ordKey(), b)
		if r.Status != 400 || r.errCode(t) != "validation_error" {
			t.Errorf("case %d %v: %d %s", i, b, r.Status, r.Body)
		}
	}
	good := ordItems(tt, 1)
	for _, key := range []string{"", strings.Repeat("k", 256), "tab\tkey", "ключ", "café"} {
		r := ordPost(t, base, btok, w.eventID, key, good)
		if r.Status != 400 || r.errCode(t) != "validation_error" {
			t.Errorf("key %q: %d %s", key, r.Status, r.Body)
		}
	}
	// 400 beats 409: the ticket type is sold out after this, and bad requests still say 400
	ordCreated(t, ordPost(t, base, btok, w.eventID, strings.Repeat("k", 255)+"", good))
	expectErr(t, ordPost(t, base, btok, w.eventID, "", good), 400, "validation_error")
	expectErr(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(tt, 0)), 400, "validation_error")
	expectErr(t, ordPost(t, base, btok, w.eventID, ordKey(), good), 409, "sold_out")
}

// "Lines for the same ticket type are added together. If the total for a ticket type
// exceeds its max_per_order, the response is 400 max_per_order_exceeded."
func TestOrderMaxPerOrderSumsLines(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 50, "max_per_order": 4})
	_, _, btok := newUser(t, base)
	expectErr(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(w.ttID, 3, w.ttID, 2)), 400, "max_per_order_exceeded")
	expectErr(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(w.ttID, 5)), 400, "max_per_order_exceeded")
	expectErr(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(w.ttID, 1<<62, w.ttID, 1<<62)), 400, "max_per_order_exceeded")
	o, _ := ordCreated(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(w.ttID, 2, w.ttID, 2)))
	if o["total_cents"] != 4*2500.0 || len(o["items"].([]any)) != 1 {
		t.Fatalf("order %v", o)
	}
	// 400 max_per_order_exceeded beats 409 sold_out
	small := ordNewWorld(t, base, map[string]any{"quantity": 2, "max_per_order": 3})
	expectErr(t, ordPost(t, base, btok, small.eventID, ordKey(), ordItems(small.ttID, 4)), 400, "max_per_order_exceeded")
	expectErr(t, ordPost(t, base, btok, small.eventID, ordKey(), ordItems(small.ttID, 3)), 409, "sold_out")
}

// "Orders are all-or-nothing. If any line can't be filled, nothing is held, and the
// response is 409 sold_out."
func TestOrderAllOrNothing(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 3})
	vip := ordNewTT(t, base, w.owner, w.orgID, w.eventID, map[string]any{"name": "VIP", "quantity": 5})
	_, _, btok := newUser(t, base)
	expectErr(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(vip, 2, w.ttID, 4)), 409, "sold_out")
	if a, b := ordRemaining(t, base, w.eventID, w.ttID), ordRemaining(t, base, w.eventID, vip); a != 3 || b != 5 {
		t.Fatalf("remaining %d %d, want 3 5", a, b)
	}
	o, _ := ordCreated(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(vip, 2, w.ttID, 3)))
	if o["total_cents"] != 5*2500.0 || len(o["items"].([]any)) != 2 {
		t.Fatalf("order %v", o)
	}
	if a, b := ordRemaining(t, base, w.eventID, w.ttID), ordRemaining(t, base, w.eventID, vip); a != 0 || b != 3 {
		t.Fatalf("remaining %d %d, want 0 3", a, b)
	}
}

// "Ordering outside the sales window, or after the event has started, returns 409 sales_closed."
// "Without sales_end, sales stay open until the event starts. Sales always close when the event starts."
func TestOrderSalesWindow(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	_, _, btok := newUser(t, base)
	later := ordNewTT(t, base, w.owner, w.orgID, w.eventID, map[string]any{"name": "Later", "sales_start": "2027-05-01T00:00:00Z"})
	early := ordNewTT(t, base, w.owner, w.orgID, w.eventID, map[string]any{"name": "Early", "sales_end": "2026-01-01T00:00:00Z"})
	open := ordNewTT(t, base, w.owner, w.orgID, w.eventID, map[string]any{"name": "Open",
		"sales_start": "2026-01-01T00:00:00Z", "sales_end": "2027-05-01T00:00:00Z"})
	expectErr(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(later, 1)), 409, "sales_closed")
	expectErr(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(early, 1)), 409, "sales_closed")
	expectErr(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(open, 1, later, 1)), 409, "sales_closed") // all or nothing
	ordCreated(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(open, 1)))

	started := ordNewEvent(t, base, w.owner, w.orgID, map[string]any{"starts_at_local": "2026-01-01T10:00", "ends_at_local": "2027-12-01T10:00"})
	stt := ordNewTT(t, base, w.owner, w.orgID, started, map[string]any{"sales_end": "2027-11-01T00:00:00Z"})
	ordPublish(t, base, w.owner, w.orgID, started)
	expectErr(t, ordPost(t, base, btok, started, ordKey(), ordItems(stt, 1)), 409, "sales_closed")
}

// "If the order total is 0, it is created directly as paid, tickets are issued
// immediately, and no ledger entry is written." "Each ticket has a code with at least 128
// bits of randomness." "A ticket's holder_email defaults to the buyer's email."
func TestOrderFreeIsPaidWithTickets(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"price_cents": 0, "quantity": 5})
	_, email, btok := newUser(t, base)
	o, tickets := ordCreated(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(w.ttID, 2)))
	if o["status"] != "paid" || o["total_cents"] != 0.0 || len(tickets) != 2 {
		t.Fatalf("order %v tickets %v", o, tickets)
	}
	codes := map[string]bool{}
	for _, x := range tickets {
		tk := x.(map[string]any)
		code, _ := tk["code"].(string)
		if tk["status"] != "valid" || tk["holder_email"] != email || tk["order_id"] != o["id"] || tk["event_id"] != w.eventID ||
			tk["ticket_type_id"] != w.ttID || len(code) < 26 || tk["checked_in_at"] != nil {
			t.Fatalf("ticket %v", tk)
		}
		codes[code] = true
	}
	if len(codes) != 2 {
		t.Fatalf("codes not unique: %v", codes)
	}
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 3 {
		t.Fatalf("remaining %d, want 3", n)
	}
	got := ordGet(t, base, "/api/orders/"+o["id"].(string), btok)
	if len(got["tickets"].([]any)) != 2 {
		t.Fatalf("order detail: %v", got)
	}
	mine := items(t, do(t, "GET", base+"/api/me/tickets", btok, nil))
	if len(mine) != 2 || mine[0]["code"] == nil {
		t.Fatalf("me/tickets %v", mine)
	}
	if n := ordSQLInt(t, `SELECT count(*) FROM ledger WHERE order_id = $1`, o["id"].(string)); n != 0 {
		t.Fatalf("ledger rows %d", n)
	}
	if s := ordSQL(t, `SELECT sold || ',' || held FROM ticket_types WHERE id = $1`, w.ttID); s != "2,0" {
		t.Fatalf("sold,held = %s", s)
	}
}

// A free order is paid like any other: order.paid fires, without ticket codes.
func TestOrderFreeEmitsOrderPaidWithoutCodes(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"price_cents": 0})
	hook := "wh_e2e" + strings.ToLower(ordKey()[4:])
	ordSQL(t, `INSERT INTO webhooks (id, org_id, url, events, secret) VALUES ($1, $2, 'http://example.com/h', ARRAY['order.paid'], 's')`, hook, w.orgID)
	_, _, btok := newUser(t, base)
	o, _ := ordCreated(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(w.ttID, 1)))
	payload := ordSQL(t, `SELECT convert_from(payload, 'UTF8') FROM webhook_events WHERE webhook_id = $1 AND type = 'order.paid'`, hook)
	if !strings.Contains(payload, o["id"].(string)) || strings.Contains(payload, `"code"`) || strings.Count(payload, `"type":"order.paid"`) != 1 {
		t.Fatalf("outbox payload %s", payload)
	}
	// a pending (paid-for) order emits nothing at creation
	p := ordNewWorld(t, base, nil)
	ordSQL(t, `INSERT INTO webhooks (id, org_id, url, events, secret) VALUES ($1, $2, 'http://example.com/h', ARRAY['order.paid'], 's')`, hook+"p", p.orgID)
	ordCreated(t, ordPost(t, base, btok, p.eventID, ordKey(), ordItems(p.ttID, 1)))
	if n := ordSQLInt(t, `SELECT count(*) FROM webhook_events WHERE webhook_id = $1`, hook+"p"); n != 0 {
		t.Fatalf("pending order emitted %d", n)
	}
}

// "The same key with the same body returns the original response with the same status
// code, and creates nothing new."
func TestOrderIdempotentReplay(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 10})
	_, _, btok := newUser(t, base)
	key := ordKey()
	a := ordPost(t, base, btok, w.eventID, key, ordItems(w.ttID, 2))
	b := ordPost(t, base, btok, w.eventID, key, ordItems(w.ttID, 2))
	if a.Status != 201 || b.Status != 201 || !bytes.Equal(a.Body, b.Body) {
		t.Fatalf("replay differs:\n%d %s\n%d %s", a.Status, a.Body, b.Status, b.Body)
	}
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 8 {
		t.Fatalf("remaining %d, want 8", n)
	}
	if mine := items(t, do(t, "GET", base+"/api/me/orders", btok, nil)); len(mine) != 1 {
		t.Fatalf("my orders %v", mine)
	}
	// a free order replays its tickets too, issuing none
	f := ordNewWorld(t, base, map[string]any{"price_cents": 0})
	fa := ordPost(t, base, btok, f.eventID, key+"f", ordItems(f.ttID, 1))
	fb := ordPost(t, base, btok, f.eventID, key+"f", ordItems(f.ttID, 1))
	if fa.Status != 201 || !bytes.Equal(fa.Body, fb.Body) || ordRemaining(t, base, f.eventID, f.ttID) != 9 {
		t.Fatalf("free replay: %s / %s", fa.Body, fb.Body)
	}
}

// "Line order and how lines are split don't make a body different."
func TestOrderIdempotentLineOrderAndSplit(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 20})
	vip := ordNewTT(t, base, w.owner, w.orgID, w.eventID, map[string]any{"name": "VIP", "quantity": 20})
	_, _, btok := newUser(t, base)
	key := ordKey()
	a, _ := ordCreated(t, ordPost(t, base, btok, w.eventID, key, ordItems(w.ttID, 3, vip, 1)))
	b, _ := ordCreated(t, ordPost(t, base, btok, w.eventID, key, ordItems(vip, 1, w.ttID, 1, w.ttID, 2)))
	if a["id"] != b["id"] {
		t.Fatalf("two orders: %v %v", a["id"], b["id"])
	}
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 17 {
		t.Fatalf("remaining %d, want 17", n)
	}
}

// "The same key with a different body returns 409 idempotency_conflict." The event is part
// of the request, and keys are "scoped per user".
func TestOrderIdempotencyConflictAndPerUser(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	other := ordNewWorld(t, base, nil)
	_, _, atok := newUser(t, base)
	_, _, btok := newUser(t, base)
	key := ordKey()
	first, _ := ordCreated(t, ordPost(t, base, atok, w.eventID, key, ordItems(w.ttID, 1)))
	expectErr(t, ordPost(t, base, atok, w.eventID, key, ordItems(w.ttID, 2)), 409, "idempotency_conflict")
	expectErr(t, ordPost(t, base, atok, other.eventID, key, ordItems(other.ttID, 1)), 409, "idempotency_conflict")
	second, _ := ordCreated(t, ordPost(t, base, btok, w.eventID, key, ordItems(w.ttID, 2)))
	if first["id"] == second["id"] {
		t.Fatal("two users with one key share an order")
	}
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 7 {
		t.Fatalf("remaining %d, want 7", n)
	}
}

// "A request that failed doesn't use up its key."
func TestOrderFailedRequestKeepsKey(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 1, "max_per_order": 2})
	_, _, btok := newUser(t, base)
	key := ordKey()
	expectErr(t, ordPost(t, base, btok, w.eventID, key, ordItems(w.ttID, 2)), 409, "sold_out")
	expectErr(t, ordPost(t, base, btok, w.eventID, key, ordItems(w.ttID, 3)), 400, "max_per_order_exceeded")
	expectErr(t, ordPost(t, base, btok, w.eventID, key, ordItems(w.ttID, 0)), 400, "validation_error")
	ordCreated(t, ordPost(t, base, btok, w.eventID, key, ordItems(w.ttID, 1)))
}

// "Overselling a ticket type even once is the most expensive bug in the scoring."
// 50 buyers at once for 10 tickets: exactly 10 units held, everyone else 409 sold_out.
func TestOrderNoOversellUnderConcurrency(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 10})
	const n = 50
	toks := make([]string, n)
	for i := range toks {
		_, _, toks[i] = newUser(t, base)
	}
	rs, errs := ordParallel(n, func(i int) (resp, error) {
		return ordSend("POST", base+"/api/events/"+w.eventID+"/orders", toks[i], ordKey(), ordItems(w.ttID, 1))
	})
	created := 0
	for i, r := range rs {
		switch {
		case errs[i] != nil:
			t.Fatalf("request %d: %v", i, errs[i])
		case r.Status == 201:
			created++
		case r.Status == 409 && r.errCode(t) == "sold_out":
		default:
			t.Fatalf("request %d: %d %s", i, r.Status, r.Body)
		}
	}
	t.Logf("50 buyers for 10 tickets: %d created, %d sold_out", created, n-created)
	if created != 10 {
		t.Fatalf("%d orders created for 10 tickets", created)
	}
	if rem := ordRemaining(t, base, w.eventID, w.ttID); rem != 0 {
		t.Fatalf("remaining %d", rem)
	}
	if got := items(t, do(t, "GET", base+"/api/orgs/"+w.orgID+"/orders?limit=100", w.owner, nil)); len(got) != 10 {
		t.Fatalf("org has %d orders", len(got))
	}
}

// Mixed quantities and two ticket types ordered in opposite line orders at once: no
// deadlock, no oversell, all or nothing, remaining always quantity minus what was ordered.
func TestOrderConcurrentMixedLines(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 10, "max_per_order": 3})
	b := ordNewTT(t, base, w.owner, w.orgID, w.eventID, map[string]any{"name": "B", "quantity": 7, "max_per_order": 3})
	const n = 40
	toks := make([]string, n)
	for i := range toks {
		_, _, toks[i] = newUser(t, base)
	}
	rs, errs := ordParallel(n, func(i int) (resp, error) {
		q := 1 + i%3
		body := ordItems(w.ttID, q, b, 1)
		if i%2 == 1 {
			body = ordItems(b, 1, w.ttID, q)
		}
		return ordSend("POST", base+"/api/events/"+w.eventID+"/orders", toks[i], ordKey(), body)
	})
	soldA, soldB := 0, 0
	for i, r := range rs {
		if errs[i] != nil {
			t.Fatalf("request %d: %v", i, errs[i])
		}
		switch r.Status {
		case 201:
			soldA += 1 + i%3
			soldB++
		case 409:
			if r.errCode(t) != "sold_out" {
				t.Fatalf("request %d: %s", i, r.Body)
			}
		default:
			t.Fatalf("request %d: %d %s", i, r.Status, r.Body)
		}
	}
	ra, rb := ordRemaining(t, base, w.eventID, w.ttID), ordRemaining(t, base, w.eventID, b)
	if soldA > 10 || soldB > 7 || ra != 10-soldA || rb != 7-soldB {
		t.Fatalf("sold A %d B %d, remaining A %d B %d", soldA, soldB, ra, rb)
	}
}

// "Concurrent requests with the same key must still produce exactly one order."
func TestOrderSameKeyConcurrency(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 50})
	_, _, btok := newUser(t, base)
	key := ordKey()
	const n = 50
	rs, errs := ordParallel(n, func(i int) (resp, error) {
		return ordSend("POST", base+"/api/events/"+w.eventID+"/orders", btok, key, ordItems(w.ttID, 2))
	})
	for i, r := range rs {
		if errs[i] != nil || r.Status != 201 || !bytes.Equal(r.Body, rs[0].Body) {
			t.Fatalf("request %d: %v %d %s", i, errs[i], r.Status, r.Body)
		}
	}
	mine := items(t, do(t, "GET", base+"/api/me/orders", btok, nil))
	t.Logf("50 requests with one key: all 201 with identical bodies, %d order(s)", len(mine))
	if len(mine) != 1 {
		t.Fatalf("%d orders", len(mine))
	}
	if rem := ordRemaining(t, base, w.eventID, w.ttID); rem != 48 {
		t.Fatalf("remaining %d, want 48", rem)
	}
}

// "GET /api/orders/{orderId} | Buyer, or owner or staff of the event's org | 200 {order, tickets}"
// "404 | Resource doesn't exist, or the caller isn't allowed to see it"
func TestOrderVisibility(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	_, staffEmail, stok := newUser(t, base)
	addMember(t, base, w.owner, w.orgID, staffEmail, "staff")
	_, _, btok := newUser(t, base)
	_, _, xtok := newUser(t, base)
	otherOwner := ordNewWorld(t, base, nil).owner
	o, _ := ordCreated(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(w.ttID, 1)))
	path := "/api/orders/" + o["id"].(string)
	for _, tok := range []string{btok, w.owner, stok} {
		got := ordGet(t, base, path, tok)
		if got["order"].(map[string]any)["id"] != o["id"] || got["tickets"] == nil {
			t.Fatalf("view: %v", got)
		}
	}
	for _, tok := range []string{xtok, otherOwner} {
		expectErr(t, do(t, "GET", base+path, tok, nil), 404, "not_found")
	}
	expectErr(t, do(t, "GET", base+path, "", nil), 401, "unauthenticated")
	expectErr(t, do(t, "GET", base+"/api/orders/ord_doesnotexist", btok, nil), 404, "not_found")
	expectErr(t, do(t, "GET", base+"/api/orders/NOPE", btok, nil), 404, "not_found")
}

// "GET /api/me/orders | 200 paginated list of the caller's orders"
// "GET /api/orgs/{orgId}/orders | Owner, staff | 200 paginated list of orders for the org's events"
// "Items come back oldest first."
func TestOrderLists(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 20})
	second := ordNewEvent(t, base, w.owner, w.orgID, nil)
	tt2 := ordNewTT(t, base, w.owner, w.orgID, second, nil)
	ordPublish(t, base, w.owner, w.orgID, second)
	other := ordNewWorld(t, base, nil)
	_, staffEmail, stok := newUser(t, base)
	addMember(t, base, w.owner, w.orgID, staffEmail, "staff")
	_, _, btok := newUser(t, base)
	_, _, ctok := newUser(t, base)

	var mine []any
	for _, x := range [][2]string{{w.eventID, w.ttID}, {second, tt2}, {w.eventID, w.ttID}} {
		o, _ := ordCreated(t, ordPost(t, base, btok, x[0], ordKey(), ordItems(x[1], 1)))
		mine = append(mine, o["id"])
	}
	theirs, _ := ordCreated(t, ordPost(t, base, ctok, w.eventID, ordKey(), ordItems(w.ttID, 2)))
	ordCreated(t, ordPost(t, base, btok, other.eventID, ordKey(), ordItems(other.ttID, 1))) // another org

	// my orders, two pages of 2
	r := do(t, "GET", base+"/api/me/orders?limit=2", btok, nil)
	page := items(t, r)
	next, _ := r.json(t)["next_cursor"].(string)
	if len(page) != 2 || page[0]["id"] != mine[0] || page[1]["id"] != mine[1] || next == "" {
		t.Fatalf("page 1: %s", r.Body)
	}
	if page[0]["items"] == nil || page[0]["status"] != "pending" {
		t.Fatalf("list item: %v", page[0])
	}
	r = do(t, "GET", base+"/api/me/orders?limit=2&cursor="+next, btok, nil)
	page = items(t, r)
	if len(page) != 2 || page[0]["id"] != mine[2] || r.json(t)["next_cursor"] != nil {
		t.Fatalf("page 2: %s", r.Body)
	}
	if got := items(t, do(t, "GET", base+"/api/me/orders", ctok, nil)); len(got) != 1 || got[0]["id"] != theirs["id"] {
		t.Fatalf("other buyer: %v", got)
	}
	expectErr(t, do(t, "GET", base+"/api/me/orders?limit=0", btok, nil), 400, "validation_error")
	expectErr(t, do(t, "GET", base+"/api/me/orders?cursor=nope", btok, nil), 400, "validation_error")
	expectErr(t, do(t, "GET", base+"/api/me/orders", "", nil), 401, "unauthenticated")

	// the org's orders: its events only, for owner and staff; 404 for anyone else
	want := append(append([]any{}, mine...), theirs["id"])
	for _, tok := range []string{w.owner, stok} {
		got := items(t, do(t, "GET", base+"/api/orgs/"+w.orgID+"/orders", tok, nil))
		var ids []any
		for _, o := range got {
			ids = append(ids, o["id"])
		}
		if fmt.Sprint(ids) != fmt.Sprint(want) {
			t.Fatalf("org orders %v, want %v", ids, want)
		}
	}
	expectErr(t, do(t, "GET", base+"/api/orgs/"+w.orgID+"/orders", btok, nil), 404, "not_found")
	expectErr(t, do(t, "GET", base+"/api/orgs/"+w.orgID+"/orders", other.owner, nil), 404, "not_found")
	expectErr(t, do(t, "GET", base+"/api/orgs/"+w.orgID+"/orders", "", nil), 401, "unauthenticated")
	expectErr(t, do(t, "GET", base+"/api/orgs/"+w.orgID+"/orders?limit=0", w.owner, nil), 400, "validation_error")
}

// "GET /api/me/tickets | 200 paginated list of tickets whose holder_email is the caller's
// email". A pending order has no tickets.
func TestOrderMyTickets(t *testing.T) {
	base := baseURL(t)
	free := ordNewWorld(t, base, map[string]any{"price_cents": 0})
	paidFor := ordNewWorld(t, base, nil)
	_, _, atok := newUser(t, base)
	_, _, btok := newUser(t, base)
	_, ta := ordCreated(t, ordPost(t, base, atok, free.eventID, ordKey(), ordItems(free.ttID, 2)))
	ordCreated(t, ordPost(t, base, atok, paidFor.eventID, ordKey(), ordItems(paidFor.ttID, 3))) // pending: no tickets
	got := items(t, do(t, "GET", base+"/api/me/tickets", atok, nil))
	if len(got) != 2 || got[0]["id"] != ta[0].(map[string]any)["id"] || got[1]["id"] != ta[1].(map[string]any)["id"] {
		t.Fatalf("me/tickets %v", got)
	}
	if got := items(t, do(t, "GET", base+"/api/me/tickets", btok, nil)); len(got) != 0 {
		t.Fatalf("other user's tickets %v", got)
	}
	r := do(t, "GET", base+"/api/me/tickets?limit=1", atok, nil)
	if len(items(t, r)) != 1 || r.json(t)["next_cursor"] == nil {
		t.Fatalf("limit=1: %s", r.Body)
	}
}

// "Unpaid orders past expires_at become expired, and their inventory is released."
// "Released inventory goes to the waitlist first." Needs the app started with
// ORDER_HOLD_SECONDS <= 5 (set the same variable for the test run).
func TestOrderExpiryReleasesHold(t *testing.T) {
	base := baseURL(t)
	hold := ordHoldSeconds()
	if hold > 5 {
		t.Skip("needs the app and this test run with ORDER_HOLD_SECONDS <= 5")
	}
	w := ordNewWorld(t, base, map[string]any{"quantity": 3})
	_, _, btok := newUser(t, base)
	o, _ := ordCreated(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(w.ttID, 2)))
	if rem := ordRemaining(t, base, w.eventID, w.ttID); rem != 1 {
		t.Fatalf("remaining %d", rem)
	}
	ordWaitExpired(t, base, btok, o["id"].(string), hold)
	if rem := ordRemaining(t, base, w.eventID, w.ttID); rem != 3 {
		t.Fatalf("remaining after expiry %d, want 3", rem)
	}
}

// An expired order's units promote the waitlist first (one per unit); the rest go on sale.
func TestOrderExpiryPromotesWaitlist(t *testing.T) {
	base := baseURL(t)
	hold := ordHoldSeconds()
	if hold > 5 {
		t.Skip("needs the app and this test run with ORDER_HOLD_SECONDS <= 5")
	}
	w := ordNewWorld(t, base, map[string]any{"quantity": 2})
	_, _, btok := newUser(t, base)
	_, _, wtok := newUser(t, base)
	o, _ := ordCreated(t, ordPost(t, base, btok, w.eventID, ordKey(), ordItems(w.ttID, 2)))
	if r := do(t, "POST", base+"/api/events/"+w.eventID+"/ticket-types/"+w.ttID+"/waitlist", wtok, nil); r.Status != 201 {
		t.Fatalf("join waitlist: %d %s", r.Status, r.Body)
	}
	ordWaitExpired(t, base, btok, o["id"].(string), hold)
	got := items(t, do(t, "GET", base+"/api/me/orders", wtok, nil))
	if len(got) != 1 || got[0]["status"] != "pending" || got[0]["total_cents"] != 2500.0 {
		t.Fatalf("waiter's orders %v", got)
	}
	if rem := ordRemaining(t, base, w.eventID, w.ttID); rem != 1 {
		t.Fatalf("remaining %d, want 1 (one unit promoted, one back on sale)", rem)
	}
}

// ordWaitExpired waits until the order shows expired (the worker runs every second).
func ordWaitExpired(t *testing.T, base, token, orderID string, hold int) {
	t.Helper()
	deadline := time.Now().Add(time.Duration(hold)*time.Second + 5*time.Second)
	for {
		st := ordGet(t, base, "/api/orders/"+orderID, token)["order"].(map[string]any)["status"]
		if st == "expired" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("order still %v after %ds", st, hold+5)
		}
		time.Sleep(250 * time.Millisecond)
	}
}
