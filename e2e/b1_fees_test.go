package e2e

// Addendum B section 2, fees and tax (piece B1). Every number is worked out here from the
// addendum's per-ticket rule: tax = (price_paid + fee) x bps / 10,000, nearest cent, halves up.

import (
	"testing"
)

// b1World is an owner, their org, a published event with tax_rate_bps and one ticket type
// with price_cents and fee_cents.
func b1World(t *testing.T, base string, price, fee, bps, quantity int) ordWorld {
	t.Helper()
	ownerID, _, tok := newUser(t, base)
	orgID := createOrg(t, base, tok)["id"].(string)
	eventID := ordNewEvent(t, base, tok, orgID, map[string]any{"tax_rate_bps": bps})
	ttID := ordNewTT(t, base, tok, orgID, eventID, map[string]any{"price_cents": price, "fee_cents": fee, "quantity": quantity})
	ordPublish(t, base, tok, orgID, eventID)
	return ordWorld{base: base, ownerID: ownerID, owner: tok, orgID: orgID, eventID: eventID, ttID: ttID}
}

// b1Money is an order's five money fields: subtotal, discount, fees, tax, total.
func b1Money(t *testing.T, o map[string]any) [5]int64 {
	t.Helper()
	var out [5]int64
	for i, k := range []string{"subtotal_cents", "discount_cents", "fees_cents", "tax_cents", "total_cents"} {
		v, ok := o[k].(float64)
		if !ok {
			t.Fatalf("order has no %s: %v", k, o)
		}
		out[i] = int64(v)
	}
	return out
}

// b1Prices is a ticket's price_paid, fee, tax and refunded cents.
func b1Prices(t *testing.T, tk map[string]any) [4]int64 {
	t.Helper()
	var out [4]int64
	for i, k := range []string{"price_paid_cents", "fee_cents", "tax_cents", "refunded_cents"} {
		v, ok := tk[k].(float64)
		if !ok {
			t.Fatalf("ticket has no %s: %v", k, tk)
		}
		out[i] = int64(v)
	}
	return out
}

// b1Order is GET /api/orders/{id}: the order and its tickets by id.
func b1Order(t *testing.T, base, token, orderID string) (map[string]any, map[string]map[string]any) {
	t.Helper()
	m := ordGet(t, base, "/api/orders/"+orderID, token)
	tickets := map[string]map[string]any{}
	for _, x := range m["tickets"].([]any) {
		tk := x.(map[string]any)
		tickets[tk["id"].(string)] = tk
	}
	return m["order"].(map[string]any), tickets
}

func b1Summary(t *testing.T, w ordWorld) [5]int64 {
	t.Helper()
	_, _, s := rfLedger(t, w.base, w.owner, w.orgID, "")
	var out [5]int64
	for i, k := range []string{"gross_cents", "refunded_cents", "net_cents", "fees_cents", "tax_cents"} {
		v, ok := s[k].(float64)
		if !ok {
			t.Fatalf("summary has no %s: %v", k, s)
		}
		out[i] = int64(v)
	}
	return out
}

// "tax_cents | (price_paid_cents + fee_cents) x tax_rate_bps / 10,000, rounded to the nearest
// cent, with halves rounded up"; per ticket, never on the order total (T34).
func TestB1TaxIsPerTicketHalvesUp(t *testing.T) {
	base := baseURL(t)
	_, _, buyer := newUser(t, base)

	// two tickets at 1250 with 13%: 162.5 -> 163 each, 326 in all. On the total (2500) it would be 325.
	w := b1World(t, base, 1250, 0, 1300, 10)
	o, _ := ordCreated(t, ordPost(t, base, buyer, w.eventID, ordKey(), ordItems(w.ttID, 2)))
	if got, want := b1Money(t, o), [5]int64{2500, 0, 0, 326, 2826}; got != want {
		t.Fatalf("2 x 1250 at 13%%: %v, want %v", got, want)
	}
	// one ticket at 2500 with 13%: exactly 325.
	w = b1World(t, base, 2500, 0, 1300, 10)
	o, _ = ordCreated(t, ordPost(t, base, buyer, w.eventID, ordKey(), ordItems(w.ttID, 1)))
	if got, want := b1Money(t, o), [5]int64{2500, 0, 0, 325, 2825}; got != want {
		t.Fatalf("1 x 2500 at 13%%: %v, want %v", got, want)
	}
	// half a cent rounds up: 50 at 1% is 0.5 -> 1; 49 at 1% is 0.49 -> 0.
	w = b1World(t, base, 50, 0, 100, 10)
	o, _ = ordCreated(t, ordPost(t, base, buyer, w.eventID, ordKey(), ordItems(w.ttID, 1)))
	if got, want := b1Money(t, o), [5]int64{50, 0, 0, 1, 51}; got != want {
		t.Fatalf("50 at 1%%: %v, want %v", got, want)
	}
	w = b1World(t, base, 49, 0, 100, 10)
	o, _ = ordCreated(t, ordPost(t, base, buyer, w.eventID, ordKey(), ordItems(w.ttID, 3)))
	if got, want := b1Money(t, o), [5]int64{147, 0, 0, 0, 147}; got != want {
		t.Fatalf("3 x 49 at 1%%: %v, want %v", got, want)
	}
	// the fee is taxed too: (100 + 50) x 1% = 1.5 -> 2. The paid ticket stores each value.
	w = b1World(t, base, 100, 50, 100, 10)
	o, _ = ordCreated(t, ordPost(t, base, buyer, w.eventID, ordKey(), ordItems(w.ttID, 1)))
	if got, want := b1Money(t, o), [5]int64{100, 0, 50, 2, 152}; got != want {
		t.Fatalf("100 + 50 fee at 1%%: %v, want %v", got, want)
	}
	if err := rfPay(base, buyer, o["id"].(string)); err != nil {
		t.Fatal(err)
	}
	_, tickets := b1Order(t, base, buyer, o["id"].(string))
	for _, tk := range tickets {
		if got, want := b1Prices(t, tk), [4]int64{100, 50, 2, 0}; got != want {
			t.Fatalf("ticket %v, want %v", got, want)
		}
	}
}

// "An order is free only when its total_cents is 0. A ticket with price 0 but a fee is not free."
func TestB1FreeOnlyAtTotalZero(t *testing.T) {
	base := baseURL(t)
	_, _, buyer := newUser(t, base)

	feeOnly := b1World(t, base, 0, 100, 0, 10)
	o, tickets := ordCreated(t, ordPost(t, base, buyer, feeOnly.eventID, ordKey(), ordItems(feeOnly.ttID, 1)))
	if o["status"] != "pending" || len(tickets) != 0 || b1Money(t, o) != [5]int64{0, 0, 100, 0, 100} {
		t.Fatalf("price 0 with a fee must be pending: %v %v", o, tickets)
	}
	if err := rfPay(base, buyer, o["id"].(string)); err != nil {
		t.Fatal(err)
	}
	if s := b1Summary(t, feeOnly); s != [5]int64{100, 0, 100, 100, 0} {
		t.Fatalf("fee-only ledger summary %v", s)
	}

	free := b1World(t, base, 0, 0, 1300, 10)
	o, tickets = ordCreated(t, ordPost(t, base, buyer, free.eventID, ordKey(), ordItems(free.ttID, 2)))
	if o["status"] != "paid" || len(tickets) != 2 || b1Money(t, o) != [5]int64{0, 0, 0, 0, 0} {
		t.Fatalf("total 0 must be paid at once: %v %v", o, tickets)
	}
	items, _, _ := rfLedger(t, base, free.owner, free.orgID, "")
	if len(items) != 0 {
		t.Fatalf("a free order writes no ledger entry: %v", items)
	}
}

// "A refund returns each ticket's price_paid_cents + tax_cents. Fees are not refunded."
// "Cancelling an event refunds everything paid, fees included." Each void ticket records
// refunded_cents, a refund's amount_cents is their sum, and the ledger agrees to the cent (T32).
// Mom's probe numbers: 2500 price, 300 fee, 13% -> 364 tax; a refund pays back 2864, a cancel 3164.
func TestB1RefundKeepsFeeEventCancelReturnsIt(t *testing.T) {
	base := baseURL(t)
	w := b1World(t, base, 2500, 300, 1300, 10)
	_, _, buyer := newUser(t, base)
	_, _, other := newUser(t, base)

	orderID, total, ts := rfBuy(t, w, buyer, 2)
	if total != 2*3164 {
		t.Fatalf("total %d, want %d", total, 2*3164)
	}
	otherID, _, ots := rfBuy(t, w, other, 1)

	r, ord := rfRefundOK(t, w, orderID, rfIDs(ts[0]))
	if r["amount_cents"].(float64) != 2864 || ord["status"] != "partially_refunded" {
		t.Fatalf("refund %v order %v", r, ord)
	}
	_, got := b1Order(t, base, buyer, orderID)
	if p := b1Prices(t, got[ts[0].ID]); p != [4]int64{2500, 300, 364, 2864} || got[ts[0].ID]["status"] != "void" {
		t.Fatalf("refunded ticket %v", got[ts[0].ID])
	}
	if p := b1Prices(t, got[ts[1].ID]); p != [4]int64{2500, 300, 364, 0} {
		t.Fatalf("valid ticket %v", p)
	}
	// gross 3 x 3164; refunded 2864; fees: three charged, none returned; tax: two tickets not void
	if s := b1Summary(t, w); s != [5]int64{9492, 2864, 6628, 900, 728} {
		t.Fatalf("summary after a refund %v", s)
	}
	// a checked-in ticket is refunded by the cancel too
	if r := do(t, "POST", base+"/api/orgs/"+w.orgID+"/events/"+w.eventID+"/check-in", w.owner, map[string]any{"code": ots[0].Code}); r.Status != 200 {
		t.Fatalf("check-in %d %s", r.Status, r.Body)
	}
	if r := do(t, "POST", base+"/api/orgs/"+w.orgID+"/events/"+w.eventID+"/cancel", w.owner, nil); r.Status != 200 {
		t.Fatalf("cancel %d %s", r.Status, r.Body)
	}
	_, got = b1Order(t, base, buyer, orderID)
	if p := b1Prices(t, got[ts[0].ID]); p[3] != 2864 {
		t.Fatalf("an already refunded ticket keeps its refund: %v", p)
	}
	if p := b1Prices(t, got[ts[1].ID]); p[3] != 3164 || got[ts[1].ID]["status"] != "void" {
		t.Fatalf("cancel returns price + fee + tax: %v", got[ts[1].ID])
	}
	_, got = b1Order(t, base, other, otherID)
	if p := b1Prices(t, got[ots[0].ID]); p[3] != 3164 {
		t.Fatalf("checked-in ticket refunded by the cancel: %v", p)
	}
	items, _, _ := rfLedger(t, base, w.owner, w.orgID, "")
	var refunds []int64
	for _, e := range items {
		if e["type"] == "refund" {
			refunds = append(refunds, int64(e["amount_cents"].(float64)))
		}
	}
	if len(refunds) != 3 || refunds[0] != 2864 || refunds[1]+refunds[2] != 2*3164 {
		t.Fatalf("refund entries %v", refunds)
	}
	// the one fee kept is the ordinary refund's; no ticket is left with tax
	if s := b1Summary(t, w); s != [5]int64{9492, 2864 + 3164 + 3164, 300, 300, 0} {
		t.Fatalf("summary after the cancel %v", s)
	}
}

// "Changing a ticket type's price or fee, or an event's tax rate, never changes orders that
// already exist." A held order is paid at the price it was created with.
func TestB1PricesFrozenAfterPatch(t *testing.T) {
	base := baseURL(t)
	w := b1World(t, base, 1000, 100, 1000, 10)
	_, _, buyer := newUser(t, base)
	want := [5]int64{1000, 0, 100, 110, 1210}

	o, _ := ordCreated(t, ordPost(t, base, buyer, w.eventID, ordKey(), ordItems(w.ttID, 1)))
	ttPath := base + "/api/orgs/" + w.orgID + "/events/" + w.eventID + "/ticket-types/" + w.ttID
	if r := do(t, "PATCH", ttPath, w.owner, map[string]any{"price_cents": 9000, "fee_cents": 900}); r.Status != 200 {
		t.Fatalf("patch ticket type %d %s", r.Status, r.Body)
	}
	if r := do(t, "PATCH", base+"/api/orgs/"+w.orgID+"/events/"+w.eventID, w.owner, map[string]any{"tax_rate_bps": 2500}); r.Status != 200 {
		t.Fatalf("patch event %d %s", r.Status, r.Body)
	}
	got, _ := b1Order(t, base, buyer, o["id"].(string))
	if b1Money(t, got) != want {
		t.Fatalf("held order changed: %v", b1Money(t, got))
	}
	if err := rfPay(base, buyer, o["id"].(string)); err != nil {
		t.Fatal(err)
	}
	got, tickets := b1Order(t, base, buyer, o["id"].(string))
	if b1Money(t, got) != want {
		t.Fatalf("paid order changed: %v", b1Money(t, got))
	}
	for _, tk := range tickets {
		if p := b1Prices(t, tk); p != [4]int64{1000, 100, 110, 0} {
			t.Fatalf("ticket priced at the new numbers: %v", p)
		}
	}
	items, _, _ := rfLedger(t, base, w.owner, w.orgID, "")
	if len(items) != 1 || items[0]["amount_cents"].(float64) != 1210 {
		t.Fatalf("payment entry %v", items)
	}
	// a new order uses the new numbers: (9000 + 900) x 25% = 2475
	n, _ := ordCreated(t, ordPost(t, base, buyer, w.eventID, ordKey(), ordItems(w.ttID, 1)))
	if got := b1Money(t, n); got != [5]int64{9000, 0, 900, 2475, 12375} {
		t.Fatalf("new order %v", got)
	}
}

// D29: a waitlist promotion is priced like any order and is paid at once only at total 0.
// Price 0 with a fee is pending, and its unit stays held for the promoted buyer.
func TestB1WaitlistPromotionIsPriced(t *testing.T) {
	base := baseURL(t)
	w := b1World(t, base, 0, 100, 1000, 1)
	_, _, holder := newUser(t, base)
	_, _, waiter := newUser(t, base)

	o, _ := ordCreated(t, ordPost(t, base, holder, w.eventID, ordKey(), ordItems(w.ttID, 1)))
	if r := do(t, "POST", base+"/api/events/"+w.eventID+"/ticket-types/"+w.ttID+"/waitlist", waiter, nil); r.Status != 201 {
		t.Fatalf("join %d %s", r.Status, r.Body)
	}
	if r := do(t, "POST", base+"/api/orders/"+o["id"].(string)+"/cancel", holder, nil); r.Status != 200 {
		t.Fatalf("cancel %d %s", r.Status, r.Body)
	}
	mine := ordGet(t, base, "/api/me/orders", waiter)["items"].([]any)
	if len(mine) != 1 {
		t.Fatalf("promoted orders %v", mine)
	}
	p := mine[0].(map[string]any)
	if p["status"] != "pending" || b1Money(t, p) != [5]int64{0, 0, 100, 10, 110} {
		t.Fatalf("promoted order %v", p)
	}
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 0 {
		t.Fatalf("remaining %d: the unit is held for the promoted buyer", n)
	}
	if err := rfPay(base, waiter, p["id"].(string)); err != nil {
		t.Fatal(err)
	}
	_, tickets := b1Order(t, base, waiter, p["id"].(string))
	for _, tk := range tickets {
		if got := b1Prices(t, tk); got != [4]int64{0, 100, 10, 0} {
			t.Fatalf("promoted ticket %v", got)
		}
	}
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 0 {
		t.Fatalf("remaining after pay %d", n)
	}
}

// "fee_cents | Integer from 0 to 100,000,000. Defaults to 0"; "tax_rate_bps | Integer from 0 to
// 2,500. Defaults to 0"; settable on create and PATCH; both in public responses.
func TestB1FieldsAndBounds(t *testing.T) {
	base := baseURL(t)
	_, _, tok := newUser(t, base)
	orgID := createOrg(t, base, tok)["id"].(string)
	evBody := map[string]any{"title": "Show", "description": "A show", "timezone": "America/Toronto",
		"starts_at_local": "2027-06-01T19:00", "ends_at_local": "2027-06-01T22:00"}
	for _, bad := range []any{-1, 2501, "100", 1.5, nil, true} {
		b := map[string]any{"tax_rate_bps": bad}
		for k, v := range evBody {
			b[k] = v
		}
		expectErr(t, do(t, "POST", base+"/api/orgs/"+orgID+"/events", tok, b), 400, "validation_error")
	}
	eventID := ordNewEvent(t, base, tok, orgID, nil)
	ev := ordGet(t, base, "/api/orgs/"+orgID+"/events/"+eventID, tok)["event"].(map[string]any)
	if ev["tax_rate_bps"] != float64(0) {
		t.Fatalf("default tax_rate_bps %v", ev["tax_rate_bps"])
	}
	ttURL := base + "/api/orgs/" + orgID + "/events/" + eventID + "/ticket-types"
	for _, bad := range []any{-1, 100_000_001, "5", 1.5, nil, true} {
		expectErr(t, do(t, "POST", ttURL, tok, map[string]any{"name": "G", "price_cents": 100, "quantity": 5, "fee_cents": bad}), 400, "validation_error")
	}
	ttID := ordNewTT(t, base, tok, orgID, eventID, nil)
	expectErr(t, do(t, "PATCH", ttURL+"/"+ttID, tok, map[string]any{"fee_cents": 100_000_001}), 400, "validation_error")
	expectErr(t, do(t, "PATCH", base+"/api/orgs/"+orgID+"/events/"+eventID, tok, map[string]any{"tax_rate_bps": 2501}), 400, "validation_error")
	if r := do(t, "PATCH", ttURL+"/"+ttID, tok, map[string]any{"fee_cents": 100_000_000}); r.Status != 200 {
		t.Fatalf("patch fee %d %s", r.Status, r.Body)
	}
	if r := do(t, "PATCH", base+"/api/orgs/"+orgID+"/events/"+eventID, tok, map[string]any{"tax_rate_bps": 2500}); r.Status != 200 {
		t.Fatalf("patch tax %d %s", r.Status, r.Body)
	}
	ordPublish(t, base, tok, orgID, eventID)
	pub := ordGet(t, base, "/api/events/"+eventID, "")
	tt := pub["ticket_types"].([]any)[0].(map[string]any)
	if pub["event"].(map[string]any)["tax_rate_bps"] != float64(2500) || tt["fee_cents"] != float64(100_000_000) {
		t.Fatalf("public view %v", pub)
	}
}
