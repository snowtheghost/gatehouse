package e2e

// F4: the order of answers on order create. D43: a replay (same key, same body) returns the
// stored response whatever has changed since. D24: a taken seat (409 seat_unavailable) comes
// before the promo 409s. Everything goes through the API.

import (
	"testing"
)

// "The same key with the same body returns the original response with the same status
// code, and creates nothing new." (D43: the line has no exception.) Four replays, each after
// a change that would refuse the request today: (a) the code switched off, (b) the code's
// ends_at moved into the past, (c) max_per_order lowered below the order, (d) the event
// cancelled. A different body under a used key, and a new key, still meet today's rules in
// today's order.
func TestOrderReplayWinsOverLaterChanges(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 50})
	off := prMust(t, w, nil)
	ended := prMust(t, w, nil)
	_, _, a := newUser(t, base)

	type sent struct {
		key  string
		body map[string]any
		resp resp
	}
	send := func(key string, body map[string]any) resp {
		return ordPost(t, base, a, w.eventID, key, body)
	}
	first := func(body map[string]any) sent {
		s := sent{key: ordKey(), body: body}
		s.resp = send(s.key, body)
		ordCreated(t, s.resp)
		return s
	}
	kOff := first(prOrderBody(w.ttID, 3, off["code"]))
	kEnded := first(prOrderBody(w.ttID, 3, ended["code"]))
	kPlain := first(ordItems(w.ttID, 3))
	all := []sent{kOff, kEnded, kPlain}
	replayAll := func(step string) {
		t.Helper()
		for i, s := range all {
			r := send(s.key, s.body)
			if r.Status != 201 || string(r.Body) != string(s.resp.Body) {
				t.Fatalf("%s: replay %d: %d %s, want the stored 201 %s", step, i, r.Status, r.Body, s.resp.Body)
			}
		}
	}

	// (a) the code is switched off: a new request with it is 400 invalid_promo_code
	if r := prPatch(t, w, w.owner, off["id"].(string), map[string]any{"active": false}); r.Status != 200 {
		t.Fatalf("switch off: %d %s", r.Status, r.Body)
	}
	expectErr(t, send(ordKey(), kOff.body), 400, "invalid_promo_code")
	replayAll("code switched off")

	// (b) the code's ends_at moves into the past
	if r := prPatch(t, w, w.owner, ended["id"].(string), map[string]any{"ends_at": "2026-01-01T00:00:00Z"}); r.Status != 200 {
		t.Fatalf("end the code: %d %s", r.Status, r.Body)
	}
	expectErr(t, send(ordKey(), kEnded.body), 400, "invalid_promo_code")
	replayAll("code ended")

	// (c) max_per_order drops below the order
	tt := do(t, "PATCH", base+"/api/orgs/"+w.orgID+"/events/"+w.eventID+"/ticket-types/"+w.ttID, w.owner, map[string]any{"max_per_order": 1})
	if tt.Status != 200 {
		t.Fatalf("lower max_per_order: %d %s", tt.Status, tt.Body)
	}
	expectErr(t, send(ordKey(), kPlain.body), 400, "max_per_order_exceeded")
	replayAll("max_per_order lowered")

	// a different body under a used key: today's order, unchanged. One that passes every
	// 400 is 409 idempotency_conflict; one that fails a 400 still gets its 400 first.
	expectErr(t, send(kPlain.key, ordItems(w.ttID, 1)), 409, "idempotency_conflict")
	expectErr(t, send(kOff.key, ordItems(w.ttID, 1)), 409, "idempotency_conflict")
	expectErr(t, send(kPlain.key, ordItems(w.ttID, 2)), 400, "max_per_order_exceeded")

	// no replay counted as another redemption (checked before the cancel, which cancels the
	// pending orders and so releases their redemptions)
	for _, p := range []map[string]any{off, ended} {
		if n := prRedemptions(t, w, p["id"].(string)); n != 1 {
			t.Fatalf("code %s: %d redemptions after the replays, want 1", p["code"], n)
		}
	}

	// (d) the event is cancelled: a new request is 404
	if r := do(t, "POST", base+"/api/orgs/"+w.orgID+"/events/"+w.eventID+"/cancel", w.owner, nil); r.Status != 200 {
		t.Fatalf("cancel event: %d %s", r.Status, r.Body)
	}
	expectErr(t, send(ordKey(), ordItems(w.ttID, 1)), 404, "not_found")
	replayAll("event cancelled")
	// a different body under a used key on a cancelled event: 404 before 409, as today
	expectErr(t, send(kPlain.key, ordItems(w.ttID, 1)), 404, "not_found")
	// a malformed body under a used key is no replay: 404 first, as today
	expectErr(t, send(kPlain.key, map[string]any{"items": []any{}}), 404, "not_found")

	// nothing new was created: three orders
	if mine := items(t, do(t, "GET", base+"/api/me/orders", a, nil)); len(mine) != 3 {
		t.Fatalf("%d orders after the replays, want 3", len(mine))
	}
}

// D24: "the 409s the base spec already has (sales closed, sold out, seat_unavailable), then
// 409 promo_code_already_used, then 409 promo_code_exhausted". A held or sold seat with a
// used-up code answers seat_unavailable, and nothing is held or redeemed.
func TestSeatUnavailableBeforePromo(t *testing.T) {
	base := baseURL(t)
	w := stNewWorld(t, base, []string{"A1", "A2", "A3"}, nil)
	p := prMust(t, w.ordWorld, map[string]any{"max_redemptions": 1})
	_, _, a := newUser(t, base)
	_, _, b := newUser(t, base)
	withCode := func(seats ...string) map[string]any {
		body := stSeats(w.ttID, seats...)
		body["promo_code"] = p["code"]
		return body
	}

	// a holds A1 and the only redemption
	held, _ := ordCreated(t, ordPost(t, base, a, w.eventID, ordKey(), withCode("A1")))
	expectErr(t, ordPost(t, base, b, w.eventID, ordKey(), withCode("A1")), 409, "seat_unavailable")       // exhausted too
	expectErr(t, ordPost(t, base, a, w.eventID, ordKey(), withCode("A1")), 409, "seat_unavailable")       // already used too
	expectErr(t, ordPost(t, base, b, w.eventID, ordKey(), withCode("A2", "A1")), 409, "seat_unavailable") // one taken seat of two
	expectErr(t, ordPost(t, base, b, w.eventID, ordKey(), withCode("A2")), 409, "promo_code_exhausted")   // free seat: the promo answers
	expectErr(t, ordPost(t, base, a, w.eventID, ordKey(), withCode("A2")), 409, "promo_code_already_used")
	stExpectMap(t, w, map[string]string{"A1": "held", "A2": "available", "A3": "available"})

	// a sold seat, the same
	stPay(t, base, a, held["id"].(string))
	expectErr(t, ordPost(t, base, b, w.eventID, ordKey(), withCode("A1")), 409, "seat_unavailable")
	expectErr(t, ordPost(t, base, a, w.eventID, ordKey(), withCode("A1")), 409, "seat_unavailable")
	stExpectMap(t, w, map[string]string{"A1": "sold", "A2": "available", "A3": "available"})
	if n := prRedemptions(t, w.ordWorld, p["id"].(string)); n != 1 {
		t.Fatalf("redemptions %d, want 1", n)
	}
	// without a code the free seats still sell
	ordCreated(t, stOrder(t, w, b, "A2"))
}
