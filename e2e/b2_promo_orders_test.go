package e2e

// Addendum B, section 1 "Using a code" (piece B2): promo codes on order create,
// redemptions, their release, idempotency, and the races.

import (
	"strings"
	"testing"
	"time"
)

// "A code that doesn't exist for this event, is inactive, is outside its time window, or
// doesn't apply to any ticket type in the order returns 400 invalid_promo_code. All four
// cases use the same message." (T35: a code's existence cannot be probed.)
func TestOrderPromoInvalidOneMessage(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 50})
	tt2 := ordNewTT(t, base, w.owner, w.orgID, w.eventID, map[string]any{"name": "VIP"})
	inactive := prMust(t, w, map[string]any{"active": false})
	future := prMust(t, w, map[string]any{"starts_at": "2030-01-01T00:00:00Z"})
	past := prMust(t, w, map[string]any{"ends_at": "2026-01-01T00:00:00Z"})
	vipOnly := prMust(t, w, map[string]any{"ticket_type_ids": []string{tt2}})
	other := ordNewWorld(t, base, nil)
	otherEvent := prMust(t, other, nil)
	_, _, buyer := newUser(t, base)

	msg := ""
	for name, code := range map[string]any{"unknown": "NO-SUCH-CODE", "inactive": inactive["code"], "not started": future["code"],
		"ended": past["code"], "no eligible line": vipOnly["code"], "another event's": otherEvent["code"],
		"too short": "ab", "bad chars": "SAVE 10!", "empty": ""} {
		r, err := prOrder(w, buyer, w.ttID, 1, code)
		if err != nil {
			t.Fatal(err)
		}
		expectErr(t, r, 400, "invalid_promo_code")
		if m := prErrMessage(t, r); msg == "" {
			msg = m
		} else if m != msg {
			t.Fatalf("%s: message %q differs from %q", name, m, msg)
		}
	}
	// nothing was held or redeemed
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 50 {
		t.Fatalf("remaining %d after refused orders", n)
	}
	for _, p := range prList(t, w) {
		if p["redemptions"] != 0.0 {
			t.Fatalf("redemptions after refused orders: %v", p)
		}
	}
	// the VIP-only code works once a VIP line is in the order
	r := ordPost(t, base, buyer, w.eventID, ordKey(), map[string]any{"promo_code": vipOnly["code"],
		"items": []any{map[string]any{"ticket_type_id": w.ttID, "quantity": 1}, map[string]any{"ticket_type_id": tt2, "quantity": 1}}})
	ordCreated(t, r)
	// a code whose window is open now works
	open := prMust(t, w, map[string]any{"starts_at": "2026-01-01T00:00:00Z", "ends_at": "2030-01-01T00:00:00Z"})
	prOrderOK(t, w, buyer, open["code"])
}

// "Matched without regard to case"; D25: promo_code null means no code. "One code per order."
func TestOrderPromoCaseAndNull(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	p := prMust(t, w, nil)
	_, _, a := newUser(t, base)
	prOrderOK(t, w, a, strings.ToLower(p["code"].(string)))
	if n := prRedemptions(t, w, p["id"].(string)); n != 1 {
		t.Fatalf("redemptions %d, want 1", n)
	}
	_, _, b := newUser(t, base)
	prOrderOK(t, w, b, nil) // null: no code
	if n := prRedemptions(t, w, p["id"].(string)); n != 1 {
		t.Fatalf("redemptions %d after an order without a code", n)
	}
	for _, bad := range []any{5, []string{p["code"].(string)}, map[string]any{"code": p["code"]}, true} {
		r, err := prOrder(w, b, w.ttID, 1, bad)
		if err != nil {
			t.Fatal(err)
		}
		expectErr(t, r, 400, "validation_error")
	}
}

// D24: bad shape 400 validation_error, then 400 invalid_promo_code, then the 409s the base
// spec has (sales_closed, sold_out), then 409 promo_code_already_used, then 409
// promo_code_exhausted.
func TestOrderPromoErrorOrder(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 2})
	closedTT := ordNewTT(t, base, w.owner, w.orgID, w.eventID, map[string]any{"name": "Closed", "sales_end": "2026-01-01T00:00:00Z"})
	one := prMust(t, w, map[string]any{"max_redemptions": 1})
	_, _, a := newUser(t, base)
	_, _, b := newUser(t, base)
	_, _, c := newUser(t, base)

	// bad shape beats a bad code
	r := ordPost(t, base, a, w.eventID, ordKey(), map[string]any{"items": []any{}, "promo_code": "NO-SUCH-CODE"})
	expectErr(t, r, 400, "validation_error")
	r = ordPost(t, base, a, w.eventID, ordKey(), map[string]any{"items": []any{map[string]any{"ticket_type_id": w.ttID, "quantity": 0}},
		"promo_code": "NO-SUCH-CODE"})
	expectErr(t, r, 400, "validation_error")
	// a bad code beats sales_closed
	r, _ = prOrder(w, a, closedTT, 1, "NO-SUCH-CODE")
	expectErr(t, r, 400, "invalid_promo_code")
	r, _ = prOrder(w, a, closedTT, 1, one["code"])
	expectErr(t, r, 409, "sales_closed")

	// a uses the code (1 of 2 left), b buys the last one without it
	prOrderOK(t, w, a, one["code"])
	ordCreated(t, ordPost(t, base, b, w.eventID, ordKey(), ordItems(w.ttID, 1)))
	// sold out and exhausted: sold_out first
	r, _ = prOrder(w, c, w.ttID, 1, one["code"])
	expectErr(t, r, 409, "sold_out")
	// a bad code beats sold_out
	r, _ = prOrder(w, c, w.ttID, 1, "NO-SUCH-CODE")
	expectErr(t, r, 400, "invalid_promo_code")

	// exhausted and already used by this user: already used first (D24)
	w2 := ordNewWorld(t, base, map[string]any{"quantity": 10})
	one2 := prMust(t, w2, map[string]any{"max_redemptions": 1})
	prOrderOK(t, w2, a, one2["code"])
	r, _ = prOrder(w2, a, w2.ttID, 1, one2["code"])
	expectErr(t, r, 409, "promo_code_already_used")
	if n := ordRemaining(t, base, w2.eventID, w2.ttID); n != 9 {
		t.Fatalf("remaining %d: a refused order held units", n)
	}
}

// D24 (changed 2:24): a user's own redemption outranks the cap. On a code at
// max_redemptions 1 that user A has used, A again gets 409 promo_code_already_used and
// user B gets 409 promo_code_exhausted.
func TestOrderPromoAlreadyUsedBeforeExhausted(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 10})
	p := prMust(t, w, map[string]any{"max_redemptions": 1})
	_, _, a := newUser(t, base)
	_, _, b := newUser(t, base)

	prOrderOK(t, w, a, p["code"])
	r, _ := prOrder(w, a, w.ttID, 1, p["code"])
	expectErr(t, r, 409, "promo_code_already_used")
	r, _ = prOrder(w, b, w.ttID, 1, p["code"])
	expectErr(t, r, 409, "promo_code_exhausted")
	if n := prRedemptions(t, w, p["id"].(string)); n != 1 {
		t.Fatalf("redemptions %d, want 1", n)
	}
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 9 {
		t.Fatalf("remaining %d: a refused order held units", n)
	}
}

// "A code that has reached max_redemptions returns 409 promo_code_exhausted." "A second
// order by the same user with the same code returns 409 promo_code_already_used, as long as
// their first order is pending or was paid." "Each order with a code counts as one
// redemption, however many tickets it has."
func TestOrderPromoExhaustedAndAlreadyUsed(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 20})
	p := prMust(t, w, map[string]any{"max_redemptions": 2})
	id := p["id"].(string)
	_, _, a := newUser(t, base)
	_, _, b := newUser(t, base)
	_, _, c := newUser(t, base)

	r, _ := prOrder(w, a, w.ttID, 3, p["code"]) // three tickets, one redemption
	o, _ := ordCreated(t, r)
	if n := prRedemptions(t, w, id); n != 1 {
		t.Fatalf("redemptions %d after one order of 3 tickets", n)
	}
	r, _ = prOrder(w, a, w.ttID, 1, p["code"])
	expectErr(t, r, 409, "promo_code_already_used") // first order pending
	if err := rfPay(base, a, o["id"].(string)); err != nil {
		t.Fatal(err)
	}
	r, _ = prOrder(w, a, w.ttID, 1, strings.ToLower(p["code"].(string)))
	expectErr(t, r, 409, "promo_code_already_used") // first order paid
	prOrderOK(t, w, b, p["code"])
	r, _ = prOrder(w, c, w.ttID, 1, p["code"])
	expectErr(t, r, 409, "promo_code_exhausted")
	if n := prRedemptions(t, w, id); n != 2 {
		t.Fatalf("redemptions %d, want 2", n)
	}
	// raising the limit lets c in
	if r := prPatch(t, w, w.owner, id, map[string]any{"max_redemptions": 3}); r.Status != 200 {
		t.Fatalf("patch: %d %s", r.Status, r.Body)
	}
	prOrderOK(t, w, c, p["code"])
	// deactivating it stops everyone
	_, _, d := newUser(t, base)
	prPatch(t, w, w.owner, id, map[string]any{"active": false, "max_redemptions": nil})
	r, _ = prOrder(w, d, w.ttID, 1, p["code"])
	expectErr(t, r, 400, "invalid_promo_code")
	// orders without a code are unaffected by any of this
	ordCreated(t, ordPost(t, base, a, w.eventID, ordKey(), ordItems(w.ttID, 1)))
}

// prSpread adds ticket types to w's event until it has n (quantity 50 each) and returns all
// their ids. Orders racing on one ticket type queue on its row lock before they reach the
// promo row, which would hide a missing promo lock; spread over n types, only the promo row
// lock stands between them (seen: without FOR UPDATE on it, these tests go red only when
// spread).
func prSpread(t *testing.T, w ordWorld, n int) []string {
	t.Helper()
	tts := []string{w.ttID}
	for len(tts) < n {
		tts = append(tts, ordNewTT(t, w.base, w.owner, w.orgID, w.eventID, map[string]any{"name": "T", "quantity": 50}))
	}
	return tts
}

// prRemainingSum is the remaining of every ticket type in tts.
func prRemainingSum(t *testing.T, w ordWorld, tts []string) int {
	t.Helper()
	sum := 0
	for _, tt := range tts {
		sum += ordRemaining(t, w.base, w.eventID, tt)
	}
	return sum
}

// "max_redemptions must never be exceeded ... even when many orders with the same code
// arrive at once." 50 users at once on max_redemptions 10, over 10 ticket types: exactly 10
// win, the other 40 get 409 promo_code_exhausted, never a 500.
func TestOrderPromoRaceMaxRedemptions(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 50})
	tts := prSpread(t, w, 10)
	p := prMust(t, w, map[string]any{"max_redemptions": 10})
	const n = 50
	tokens := make([]string, n)
	for i := range tokens {
		_, _, tokens[i] = newUser(t, base)
	}
	rs, errs := ordParallel(n, func(i int) (resp, error) { return prOrder(w, tokens[i], tts[i%len(tts)], 2, p["code"]) })
	won, lost := 0, 0
	for i, r := range rs {
		if errs[i] != nil {
			t.Fatalf("request %d: %v", i, errs[i])
		}
		switch {
		case r.Status == 201:
			won++
		case r.Status == 409 && r.errCode(t) == "promo_code_exhausted":
			lost++
		default:
			t.Fatalf("request %d: %d %s", i, r.Status, r.Body)
		}
	}
	if won != 10 || lost != 40 {
		t.Fatalf("%d won, %d exhausted; want 10 and 40", won, lost)
	}
	if got := prRedemptions(t, w, p["id"].(string)); got != 10 {
		t.Fatalf("redemptions %d, want 10", got)
	}
	if left := prRemainingSum(t, w, tts); left != 500-20 {
		t.Fatalf("remaining %d, want 480: a losing order held units", left)
	}
}

// "a user must never redeem a code twice, even when many orders with the same code arrive
// at once." One user, 20 orders at once under 20 keys, over 10 ticket types: exactly one
// wins, 19 get 409 promo_code_already_used.
func TestOrderPromoRaceOneUser(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 50})
	tts := prSpread(t, w, 10)
	p := prMust(t, w, nil)
	_, _, buyer := newUser(t, base)
	const n = 20
	rs, errs := ordParallel(n, func(i int) (resp, error) { return prOrder(w, buyer, tts[i%len(tts)], 1, p["code"]) })
	won, used := 0, 0
	for i, r := range rs {
		if errs[i] != nil {
			t.Fatalf("request %d: %v", i, errs[i])
		}
		switch {
		case r.Status == 201:
			won++
		case r.Status == 409 && r.errCode(t) == "promo_code_already_used":
			used++
		default:
			t.Fatalf("request %d: %d %s", i, r.Status, r.Body)
		}
	}
	if won != 1 || used != n-1 {
		t.Fatalf("%d won, %d already used; want 1 and %d", won, used, n-1)
	}
	if got := prRedemptions(t, w, p["id"].(string)); got != 1 {
		t.Fatalf("redemptions %d, want 1", got)
	}
	if left := prRemainingSum(t, w, tts); left != 499 {
		t.Fatalf("remaining %d, want 499", left)
	}
}

// Lowering max_redemptions while orders arrive never lets the count end above the limit:
// a PATCH that succeeded saw at most that many, and every later order sees the new limit.
func TestOrderPromoRacePatchMax(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 50})
	tts := prSpread(t, w, 10)
	p := prMust(t, w, nil)
	id := p["id"].(string)
	const n = 30
	tokens := make([]string, n)
	for i := range tokens {
		_, _, tokens[i] = newUser(t, base)
	}
	rs, errs := ordParallel(n+1, func(i int) (resp, error) {
		if i == n/3 {
			return ordSend("PATCH", base+prPath(w, id), w.owner, "", map[string]any{"max_redemptions": 5})
		}
		if i > n/3 {
			i--
		}
		return prOrder(w, tokens[i], tts[i%len(tts)], 1, p["code"])
	})
	patched := false
	for i, r := range rs {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		switch {
		case i == n/3 && r.Status == 200:
			patched = true
		case i == n/3 && r.Status == 409 && r.errCode(t) == "max_redemptions_below_used":
		case i != n/3 && (r.Status == 201 || r.Status == 409 && r.errCode(t) == "promo_code_exhausted"):
		default:
			t.Fatalf("request %d: %d %s", i, r.Status, r.Body)
		}
	}
	got := prRedemptions(t, w, id)
	if patched && got > 5 {
		t.Fatalf("PATCH to 5 succeeded but %d redemptions", got)
	}
	if !patched && got <= 5 {
		t.Fatalf("PATCH refused but only %d redemptions", got)
	}
}

// "If the order expires or is cancelled before it is paid, the redemption is released: the
// count goes down by one, and the user can use the code again."
func TestOrderPromoReleaseOnCancel(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	p := prMust(t, w, map[string]any{"max_redemptions": 1})
	id := p["id"].(string)
	_, _, a := newUser(t, base)
	_, _, b := newUser(t, base)
	o := prOrderOK(t, w, a, p["code"])
	r, _ := prOrder(w, b, w.ttID, 1, p["code"])
	expectErr(t, r, 409, "promo_code_exhausted")
	if r := payCancel(t, base, a, o["id"].(string)); r.Status != 200 {
		t.Fatalf("cancel: %d %s", r.Status, r.Body)
	}
	if n := prRedemptions(t, w, id); n != 0 {
		t.Fatalf("redemptions %d after cancel, want 0", n)
	}
	prOrderOK(t, w, a, p["code"]) // the same user again
	if n := prRedemptions(t, w, id); n != 1 {
		t.Fatalf("redemptions %d, want 1", n)
	}
	// cancel again, then b gets it
	o2 := ordGet(t, base, "/api/me/orders", a)["items"].([]any)
	last := o2[len(o2)-1].(map[string]any)["id"].(string)
	if r := payCancel(t, base, a, last); r.Status != 200 {
		t.Fatalf("cancel: %d %s", r.Status, r.Body)
	}
	prOrderOK(t, w, b, p["code"])
}

// Expiry releases the redemption too. The hold is ended in the database (or waited out
// when the app runs with a short ORDER_HOLD_SECONDS); the expiry worker runs every second.
func TestOrderPromoReleaseOnExpiry(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	p := prMust(t, w, map[string]any{"max_redemptions": 1})
	id := p["id"].(string)
	_, _, a := newUser(t, base)
	o := prOrderOK(t, w, a, p["code"])
	oid := o["id"].(string)
	if hold := ordHoldSeconds(); hold <= 10 {
		time.Sleep(time.Duration(hold+1) * time.Second)
	} else {
		evSQL(t, `UPDATE orders SET expires_at = now() - interval '1 second' WHERE id = $1`, oid)
	}
	deadline := time.Now().Add(15 * time.Second)
	for rfOrderStatus(t, base, a, oid) != "expired" {
		if time.Now().After(deadline) {
			t.Fatal("order never expired")
		}
		time.Sleep(300 * time.Millisecond)
	}
	if n := prRedemptions(t, w, id); n != 0 {
		t.Fatalf("redemptions %d after expiry, want 0", n)
	}
	prOrderOK(t, w, a, p["code"])
}

// "Refunds never release a redemption."
func TestOrderPromoRefundKeeps(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 10})
	p := prMust(t, w, map[string]any{"max_redemptions": 1})
	id := p["id"].(string)
	_, _, a := newUser(t, base)
	_, _, b := newUser(t, base)
	r, _ := prOrder(w, a, w.ttID, 2, p["code"])
	o, _ := ordCreated(t, r)
	oid := o["id"].(string)
	if err := rfPay(base, a, oid); err != nil {
		t.Fatal(err)
	}
	ts := rfTickets(t, base, a, oid)
	rfRefundOK(t, w, oid, rfIDs(ts[0]))
	rfRefundOK(t, w, oid, rfIDs(ts[1])) // fully refunded now
	if st := rfOrderStatus(t, base, a, oid); st != "refunded" {
		t.Fatalf("order %s", st)
	}
	if n := prRedemptions(t, w, id); n != 1 {
		t.Fatalf("redemptions %d after refunds, want 1", n)
	}
	r, _ = prOrder(w, b, w.ttID, 1, p["code"])
	expectErr(t, r, 409, "promo_code_exhausted") // the refunded order still counts
	r, _ = prOrder(w, a, w.ttID, 1, p["code"])
	expectErr(t, r, 409, "promo_code_already_used") // and is still a's (D24: before exhausted)
	if r := prPatch(t, w, w.owner, id, map[string]any{"max_redemptions": nil}); r.Status != 200 {
		t.Fatalf("patch: %d %s", r.Status, r.Body)
	}
	r, _ = prOrder(w, a, w.ttID, 1, p["code"])
	expectErr(t, r, 409, "promo_code_already_used")
	prOrderOK(t, w, b, p["code"])
}

// Event cancel cancels pending orders before they are paid, so their redemptions are
// released; paid orders are refunded, and refunds never release one.
func TestOrderPromoEventCancel(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	p := prMust(t, w, nil)
	id := p["id"].(string)
	_, _, a := newUser(t, base)
	_, _, b := newUser(t, base)
	prOrderOK(t, w, a, p["code"]) // stays pending
	ob := prOrderOK(t, w, b, p["code"])
	if err := rfPay(base, b, ob["id"].(string)); err != nil {
		t.Fatal(err)
	}
	if n := prRedemptions(t, w, id); n != 2 {
		t.Fatalf("redemptions %d before cancel", n)
	}
	cxCancelOK(t, w)
	if n := prRedemptions(t, w, id); n != 1 {
		t.Fatalf("redemptions %d after event cancel, want 1 (the paid order's)", n)
	}
}

// "The promo code is part of the body for idempotency. The same key with a different code,
// or with a code where there was none, returns 409 idempotency_conflict. A replay doesn't
// count as another redemption." D25: save10 and SAVE10 are one body; null is no code.
func TestOrderPromoIdempotency(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 50})
	p := prMust(t, w, map[string]any{"max_redemptions": 1})
	q := prMust(t, w, nil)
	id := p["id"].(string)
	code := p["code"].(string)
	_, _, a := newUser(t, base)

	k1 := ordKey()
	first := ordPost(t, base, a, w.eventID, k1, prOrderBody(w.ttID, 1, strings.ToLower(code)))
	ordCreated(t, first)
	again := ordPost(t, base, a, w.eventID, k1, prOrderBody(w.ttID, 1, code)) // exhausted now, but a replay
	if again.Status != 201 || string(again.Body) != string(first.Body) {
		t.Fatalf("replay: %d %s", again.Status, again.Body)
	}
	if n := prRedemptions(t, w, id); n != 1 {
		t.Fatalf("redemptions %d after a replay, want 1", n)
	}
	expectErr(t, ordPost(t, base, a, w.eventID, k1, ordItems(w.ttID, 1)), 409, "idempotency_conflict")
	expectErr(t, ordPost(t, base, a, w.eventID, k1, prOrderBody(w.ttID, 1, nil)), 409, "idempotency_conflict")
	expectErr(t, ordPost(t, base, a, w.eventID, k1, prOrderBody(w.ttID, 1, q["code"])), 409, "idempotency_conflict")

	k2 := ordKey()
	plain := ordPost(t, base, a, w.eventID, k2, ordItems(w.ttID, 1))
	ordCreated(t, plain)
	expectErr(t, ordPost(t, base, a, w.eventID, k2, prOrderBody(w.ttID, 1, q["code"])), 409, "idempotency_conflict")
	if r := ordPost(t, base, a, w.eventID, k2, prOrderBody(w.ttID, 1, nil)); r.Status != 201 || string(r.Body) != string(plain.Body) {
		t.Fatalf("null code replay of a body without one: %d %s", r.Status, r.Body)
	}
	if n := prRedemptions(t, w, q["id"].(string)); n != 0 {
		t.Fatalf("redemptions of q %d after conflicts, want 0", n)
	}

	// ten copies of one request at once: one order, one redemption, ten identical answers
	_, _, b := newUser(t, base)
	k3 := ordKey()
	rs, errs := ordParallel(10, func(int) (resp, error) {
		return ordSend("POST", base+"/api/events/"+w.eventID+"/orders", b, k3, prOrderBody(w.ttID, 1, q["code"]))
	})
	for i, r := range rs {
		if errs[i] != nil || r.Status != 201 || string(r.Body) != string(rs[0].Body) {
			t.Fatalf("copy %d: %v %d %s", i, errs[i], r.Status, r.Body)
		}
	}
	if n := prRedemptions(t, w, q["id"].(string)); n != 1 {
		t.Fatalf("redemptions %d after ten copies, want 1", n)
	}
}
