package e2e

// Addendum B (pieces B1 and B2): what a promo code takes off. "A promo discount per ticket
// is floor(price_cents x discount_value / 100) for percent, and min(discount_value,
// price_cents) for amount. It only applies to tickets of eligible ticket types."
// "price_paid_cents | The ticket type's price_cents, minus any promo discount";
// "fee_cents | ... Promo codes never discount fees."

import "testing"

// Percent: floor per ticket, fees untouched, tax on the discounted price plus the fee, the
// order's sums over its tickets; the tickets issued at payment carry the same prices.
func TestOrderPromoPercentDiscount(t *testing.T) {
	base := baseURL(t)
	w := b1World(t, base, 2500, 300, 1300, 20)
	p := prMust(t, w, map[string]any{"discount_type": "percent", "discount_value": 15})
	_, _, buyer := newUser(t, base)
	r, _ := prOrder(w, buyer, w.ttID, 2, p["code"])
	o, _ := ordCreated(t, r)
	// per ticket: discount floor(2500 x 15 / 100) = 375, paid 2125, fee 300,
	// tax (2125 + 300) x 1300 / 10000 = 315.25 -> 315
	if got := b1Money(t, o); got != [5]int64{5000, 750, 600, 630, 5480} {
		t.Fatalf("order money %v, want [5000 750 600 630 5480]", got)
	}
	if err := rfPay(base, buyer, o["id"].(string)); err != nil {
		t.Fatal(err)
	}
	_, tickets := b1Order(t, base, buyer, o["id"].(string))
	if len(tickets) != 2 {
		t.Fatalf("%d tickets", len(tickets))
	}
	for _, tk := range tickets {
		if got := b1Prices(t, tk); got != [4]int64{2125, 300, 315, 0} {
			t.Fatalf("ticket prices %v, want [2125 300 315 0]", got)
		}
	}

	// floor, not rounding: 15% of 999 is 149.85 -> 149
	w2 := b1World(t, base, 999, 0, 0, 5)
	p2 := prMust(t, w2, map[string]any{"discount_type": "percent", "discount_value": 15})
	o2 := prOrderOK(t, w2, buyer, p2["code"])
	if got := b1Money(t, o2); got != [5]int64{999, 149, 0, 0, 850} {
		t.Fatalf("floor: %v", got)
	}
}

// Amount: min(value, price) per ticket, so it never goes below 0, and the fee stays: a
// ticket whose price is fully discounted but has a fee is not free.
func TestOrderPromoAmountDiscount(t *testing.T) {
	base := baseURL(t)
	w := b1World(t, base, 2500, 0, 0, 20)
	small := prMust(t, w, map[string]any{"discount_type": "amount", "discount_value": 500})
	_, _, a := newUser(t, base)
	r, _ := prOrder(w, a, w.ttID, 3, small["code"])
	o, _ := ordCreated(t, r)
	if got := b1Money(t, o); got != [5]int64{7500, 1500, 0, 0, 6000} {
		t.Fatalf("amount 500 x 3: %v", got)
	}

	wf := b1World(t, base, 2500, 200, 1000, 20)
	big := prMust(t, wf, map[string]any{"discount_type": "amount", "discount_value": 9999})
	_, _, b := newUser(t, base)
	ob := prOrderOK(t, wf, b, big["code"])
	// paid 0, fee 200, tax 20: pending, not free
	if got := b1Money(t, ob); got != [5]int64{2500, 2500, 200, 20, 220} || ob["status"] != "pending" {
		t.Fatalf("over-sized amount: %v %v", got, ob["status"])
	}
}

// A 100% code on a ticket with no fee makes the order free: paid at once, tickets issued,
// and it still counts as a redemption.
func TestOrderPromoFullDiscountIsFree(t *testing.T) {
	base := baseURL(t)
	w := b1World(t, base, 4000, 0, 1300, 10)
	p := prMust(t, w, map[string]any{"discount_type": "percent", "discount_value": 100})
	_, _, a := newUser(t, base)
	o, tickets := ordCreated(t, ordPost(t, base, a, w.eventID, ordKey(), prOrderBody(w.ttID, 2, p["code"])))
	if o["status"] != "paid" || len(tickets) != 2 || b1Money(t, o) != [5]int64{8000, 8000, 0, 0, 0} {
		t.Fatalf("free order: %v %v", o, tickets)
	}
	if n := prRedemptions(t, w, p["id"].(string)); n != 1 {
		t.Fatalf("redemptions %d", n)
	}
	r, _ := prOrder(w, a, w.ttID, 1, p["code"])
	expectErr(t, r, 409, "promo_code_already_used")
}

// "The code only discounts those [ticket types]": in an order of two ticket types, only
// the eligible one is discounted.
func TestOrderPromoOnlyEligibleTypes(t *testing.T) {
	base := baseURL(t)
	w := b1World(t, base, 1000, 100, 0, 20)
	vip := ordNewTT(t, base, w.owner, w.orgID, w.eventID, map[string]any{"name": "VIP", "price_cents": 5000, "fee_cents": 100})
	p := prMust(t, w, map[string]any{"discount_type": "percent", "discount_value": 50, "ticket_type_ids": []string{vip}})
	_, _, a := newUser(t, base)
	r := ordPost(t, base, a, w.eventID, ordKey(), map[string]any{"promo_code": p["code"], "items": []any{
		map[string]any{"ticket_type_id": w.ttID, "quantity": 2}, map[string]any{"ticket_type_id": vip, "quantity": 1}}})
	o, _ := ordCreated(t, r)
	// general 2 x 1000 undiscounted, VIP 5000 - 2500; fees 3 x 100
	if got := b1Money(t, o); got != [5]int64{7000, 2500, 300, 0, 4800} {
		t.Fatalf("mixed order: %v", got)
	}
	if err := rfPay(base, a, o["id"].(string)); err != nil {
		t.Fatal(err)
	}
	_, tickets := b1Order(t, base, a, o["id"].(string))
	paid := map[string][]int64{}
	for _, tk := range tickets {
		paid[tk["ticket_type_id"].(string)] = append(paid[tk["ticket_type_id"].(string)], b1Prices(t, tk)[0])
	}
	if len(paid[w.ttID]) != 2 || paid[w.ttID][0] != 1000 || paid[w.ttID][1] != 1000 || len(paid[vip]) != 1 || paid[vip][0] != 2500 {
		t.Fatalf("ticket prices paid %v", paid)
	}
}

// "Waitlist promotions never use promo codes": a waiter who used a code on an order that was
// cancelled, then promoted, gets a full-price order, and the code's count is untouched.
func TestOrderPromoWaitlistPromotionUsesNoCode(t *testing.T) {
	base := baseURL(t)
	w := b1World(t, base, 2000, 0, 0, 1)
	p := prMust(t, w, map[string]any{"discount_type": "amount", "discount_value": 500})
	_, _, holder := newUser(t, base)
	_, _, waiter := newUser(t, base)
	o := prOrderOK(t, w, holder, p["code"])
	if r := do(t, "POST", base+"/api/events/"+w.eventID+"/ticket-types/"+w.ttID+"/waitlist", waiter, nil); r.Status != 201 {
		t.Fatalf("join %d %s", r.Status, r.Body)
	}
	if r := payCancel(t, base, holder, o["id"].(string)); r.Status != 200 {
		t.Fatalf("cancel %d %s", r.Status, r.Body)
	}
	mine := ordGet(t, base, "/api/me/orders", waiter)["items"].([]any)
	if len(mine) != 1 {
		t.Fatalf("promoted orders %v", mine)
	}
	if got := b1Money(t, mine[0].(map[string]any)); got != [5]int64{2000, 0, 0, 0, 2000} {
		t.Fatalf("promoted order %v: no code applies", got)
	}
	if n := prRedemptions(t, w, p["id"].(string)); n != 0 {
		t.Fatalf("redemptions %d after the cancel and a promotion", n)
	}
}
