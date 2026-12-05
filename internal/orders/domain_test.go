package orders

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
)

func code(err error) string {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	if err != nil {
		return "other: " + err.Error()
	}
	return ""
}

// "Lines for the same ticket type are added together"; "Line order and how lines are split
// don't make a body different."
func TestMergeLinesSumsAndSorts(t *testing.T) {
	a, err := MergeLines([]Line{{"tt_b", 1}, {"tt_a", 3}, {"tt_b", 2}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := MergeLines([]Line{{"tt_a", 1}, {"tt_b", 3}, {"tt_a", 2}})
	if !slices.Equal(a, []Line{{"tt_a", 3}, {"tt_b", 3}}) || !slices.Equal(a, b) {
		t.Fatalf("merged %v and %v", a, b)
	}
}

func TestMergeLinesRejectsBadLines(t *testing.T) {
	for _, lines := range [][]Line{nil, {}, {{"tt_a", 0}}, {{"tt_a", -1}}, {{"", 1}}, {{"tt_a", 1}, {"tt_b", 0}}} {
		if _, err := MergeLines(lines); code(err) != apperr.Validation {
			t.Errorf("%v: got %v", lines, err)
		}
	}
}

// Huge quantities can't overflow the sum into something that passes max_per_order.
func TestMergeLinesCapsHugeQuantities(t *testing.T) {
	huge := int(^uint(0) >> 1)
	got, err := MergeLines([]Line{{"tt_a", huge}, {"tt_a", huge}, {"tt_a", 1}})
	if err != nil || got[0].Quantity != lineCap {
		t.Fatalf("got %v %v", got, err)
	}
	tts := map[string]events.TicketType{"tt_a": {ID: "tt_a", EventID: "evt_1", MaxPerOrder: 1000}}
	if c := code(CheckLines("evt_1", got, tts)); c != apperr.MaxPerOrderExceeded {
		t.Fatalf("capped line: %s", c)
	}
}

func TestCheckLines(t *testing.T) {
	tts := map[string]events.TicketType{
		"tt_a": {ID: "tt_a", EventID: "evt_1", MaxPerOrder: 4},
		"tt_x": {ID: "tt_x", EventID: "evt_2", MaxPerOrder: 4},
	}
	cases := []struct {
		lines []Line
		want  string
	}{
		{[]Line{{"tt_a", 4}}, ""},
		{[]Line{{"tt_a", 5}}, apperr.MaxPerOrderExceeded},
		{[]Line{{"tt_missing", 1}}, apperr.Validation},
		{[]Line{{"tt_x", 1}}, apperr.Validation}, // another event's ticket type
	}
	for _, c := range cases {
		if got := code(CheckLines("evt_1", c.lines, tts)); got != c.want {
			t.Errorf("%v: got %q want %q", c.lines, got, c.want)
		}
	}
}

func at(t time.Time) *clock.Time { c := clock.T(t); return &c }

// "Ordering outside the sales window, or after the event has started, returns 409
// sales_closed." "Without sales_end, sales stay open until the event starts."
func TestSalesOpen(t *testing.T) {
	now := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	start := now.Add(24 * time.Hour)
	cases := []struct {
		name  string
		tt    events.TicketType
		start time.Time
		want  bool
	}{
		{"no window", events.TicketType{}, start, true},
		{"before sales_start", events.TicketType{SalesStart: at(now.Add(time.Second))}, start, false},
		{"at sales_start", events.TicketType{SalesStart: at(now)}, start, true},
		{"before sales_end", events.TicketType{SalesEnd: at(now.Add(time.Second))}, start, true},
		{"at sales_end", events.TicketType{SalesEnd: at(now)}, start, false},
		{"after sales_end", events.TicketType{SalesEnd: at(now.Add(-time.Hour))}, start, false},
		{"event started", events.TicketType{}, now.Add(-time.Minute), false},
		{"event starts now", events.TicketType{}, now, false},
		{"sales_end after start", events.TicketType{SalesEnd: at(now.Add(48 * time.Hour))}, now, false},
	}
	for _, c := range cases {
		if got := SalesOpen(c.tt, c.start, now); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

// All or nothing: one closed or one short line fails the whole order.
func TestCheckOnSaleAndRemaining(t *testing.T) {
	now := time.Now()
	start := now.Add(time.Hour)
	tts := map[string]events.TicketType{
		"tt_a": {ID: "tt_a", Remaining: 5},
		"tt_b": {ID: "tt_b", Remaining: 1},
		"tt_c": {ID: "tt_c", Remaining: 0, SalesEnd: at(now.Add(-time.Minute))},
	}
	cases := []struct {
		lines          []Line
		onSale, remain string
	}{
		{[]Line{{"tt_a", 5}, {"tt_b", 1}}, "", ""},
		{[]Line{{"tt_a", 5}, {"tt_b", 2}}, "", apperr.SoldOut},
		{[]Line{{"tt_a", 6}}, "", apperr.SoldOut},
		{[]Line{{"tt_a", 1}, {"tt_c", 1}}, apperr.SalesClosed, apperr.SoldOut},
	}
	for _, c := range cases {
		if got := code(CheckOnSale(c.lines, tts, start, now)); got != c.onSale {
			t.Errorf("on sale %v: got %q want %q", c.lines, got, c.onSale)
		}
		if got := code(CheckRemaining(c.lines, tts)); got != c.remain {
			t.Errorf("remaining %v: got %q want %q", c.lines, got, c.remain)
		}
	}
}

// "If the order total is 0, it is created directly as paid"; otherwise it holds for
// ORDER_HOLD_SECONDS and returns expires_at.
func TestNewOrderPricesAndHolds(t *testing.T) {
	now := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	tts := map[string]events.TicketType{"tt_a": {ID: "tt_a", PriceCents: 2500}, "tt_free": {ID: "tt_free", PriceCents: 0}}
	o := NewOrder("ord_1", "org_1", "evt_1", "usr_1", []Line{{"tt_a", 2}, {"tt_free", 3}}, tts, nil, 0, now, 10*time.Minute)
	if o.Status != Pending || o.TotalCents != 5000 || o.ExpiresAt == nil || !o.ExpiresAt.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("pending: %+v", o)
	}
	if !slices.Equal(o.Items, []Item{{"tt_a", 2, 2500, 2500, 0, 0}, {"tt_free", 3, 0, 0, 0, 0}}) {
		t.Fatalf("items %+v", o.Items)
	}
	free := NewOrder("ord_2", "org_1", "evt_1", "usr_1", []Line{{"tt_free", 2}}, tts, nil, 0, now, 10*time.Minute)
	if free.Status != Paid || free.TotalCents != 0 || free.ExpiresAt != nil {
		t.Fatalf("free: %+v", free)
	}
}

// Addendum B: tax_cents = (price_paid_cents + fee_cents) x tax_rate_bps / 10,000, rounded to
// the nearest cent with halves up, per ticket (T34). price_paid = price - discount.
func TestPriceTicketRoundsPerTicketHalvesUp(t *testing.T) {
	for _, c := range []struct {
		price, discount, fee int64
		bps                  int
		want                 TicketPrice
	}{
		{1250, 0, 0, 1300, TicketPrice{1250, 0, 163}},      // 162.5 -> 163
		{2500, 0, 0, 1300, TicketPrice{2500, 0, 325}},      // exact
		{50, 0, 0, 100, TicketPrice{50, 0, 1}},             // 0.5 -> 1
		{49, 0, 0, 100, TicketPrice{49, 0, 0}},             // 0.49 -> 0
		{100, 0, 50, 100, TicketPrice{100, 50, 2}},         // the fee is taxed: 1.5 -> 2
		{2500, 0, 300, 1300, TicketPrice{2500, 300, 364}},  // Mom's probe
		{1000, 250, 100, 1300, TicketPrice{750, 100, 111}}, // a discount lowers the price paid only: 110.5 -> 111
		{999, 0, 0, 2500, TicketPrice{999, 0, 250}},        // 249.75 -> 250
		{1, 0, 100_000_000, 1300, TicketPrice{1, 100_000_000, 13_000_000}},
		{100_000_000, 0, 100_000_000, 2500, TicketPrice{100_000_000, 100_000_000, 50_000_000}},
		{0, 0, 0, 2500, TicketPrice{0, 0, 0}},
		{1000, 1000, 0, 1300, TicketPrice{0, 0, 0}},
		{1000, 0, 100, 0, TicketPrice{1000, 100, 0}},
	} {
		if got := PriceTicket(c.price, c.discount, c.fee, c.bps); got != c.want {
			t.Errorf("PriceTicket(%d, %d, %d, %d) = %+v, want %+v", c.price, c.discount, c.fee, c.bps, got, c.want)
		}
	}
}

// Orders return sums over their tickets: two tickets at 1250 with 13% pay 2 x 163 = 326 tax,
// not 13% of 2500 (325). total = subtotal - discount + fees + tax.
func TestNewOrderSumsPerTicketPrices(t *testing.T) {
	now := time.Now()
	tts := map[string]events.TicketType{
		"tt_a": {ID: "tt_a", PriceCents: 1250, FeeCents: 0},
		"tt_b": {ID: "tt_b", PriceCents: 1000, FeeCents: 100},
	}
	o := NewOrder("ord_1", "org_1", "evt_1", "usr_1", []Line{{"tt_a", 2}, {"tt_b", 1}}, tts, map[string]int64{"tt_b": 250}, 1300, now, time.Minute)
	got := [5]int64{o.SubtotalCents, o.DiscountCents, o.FeesCents, o.TaxCents, o.TotalCents}
	if want := [5]int64{3500, 250, 100, 2*163 + 111, 3500 - 250 + 100 + 437}; got != want {
		t.Fatalf("sums %v, want %v", got, want)
	}
	if !slices.Equal(o.Items, []Item{{"tt_a", 2, 1250, 1250, 0, 163}, {"tt_b", 1, 1000, 750, 100, 111}}) {
		t.Fatalf("items %+v", o.Items)
	}
}

// "An order is free only when its total_cents is 0. A ticket with price 0 but a fee is not
// free." Price 0 with tax and no fee is still 0.
func TestNewOrderFreeOnlyAtTotalZero(t *testing.T) {
	now := time.Now()
	tts := map[string]events.TicketType{"tt_fee": {ID: "tt_fee", FeeCents: 100}, "tt_zero": {ID: "tt_zero"}}
	if o := NewOrder("o1", "org", "evt", "usr", []Line{{"tt_fee", 1}}, tts, nil, 1000, now, time.Minute); o.Status != Pending || o.TotalCents != 110 {
		t.Fatalf("fee only: %+v", o)
	}
	if o := NewOrder("o2", "org", "evt", "usr", []Line{{"tt_zero", 3}}, tts, nil, 2500, now, time.Minute); o.Status != Paid || o.TotalCents != 0 {
		t.Fatalf("total 0: %+v", o)
	}
}

// Only the transaction that creates a pending hold may commit without waiting for disk
// (Wren 12:23). A free order is paid at once with tickets, so it always waits, and so does
// every order in any other status.
func TestMayCommitAsyncOnlyForPendingHolds(t *testing.T) {
	tts := map[string]events.TicketType{"tt_paid": {ID: "tt_paid", PriceCents: 500}, "tt_free": {ID: "tt_free", PriceCents: 0}}
	now := time.Now()
	hold := NewOrder("ord_a", "org_a", "evt_a", "usr_a", []Line{{"tt_paid", 2}}, tts, nil, 0, now, time.Minute)
	if hold.Status != Pending || !MayCommitAsync(hold) {
		t.Fatalf("pending hold: status %s, async %v", hold.Status, MayCommitAsync(hold))
	}
	free := NewOrder("ord_b", "org_a", "evt_a", "usr_a", []Line{{"tt_free", 2}}, tts, nil, 0, now, time.Minute)
	if free.Status != Paid || MayCommitAsync(free) {
		t.Fatalf("free order: status %s, async %v", free.Status, MayCommitAsync(free))
	}
	for _, s := range []string{Paid, Cancelled, Expired, PartiallyRefunded, Refunded} {
		if MayCommitAsync(Order{Status: s}) {
			t.Fatalf("%s must commit synchronously", s)
		}
	}
}
