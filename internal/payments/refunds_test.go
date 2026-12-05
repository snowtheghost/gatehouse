package payments

import (
	"errors"
	"slices"
	"testing"

	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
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

func TestCanonicalTicketIDs(t *testing.T) {
	in := []string{"tkt_b", "tkt_a", "tkt_b"}
	if got := CanonicalTicketIDs(in); !slices.Equal(got, []string{"tkt_a", "tkt_b"}) {
		t.Fatalf("got %v", got)
	}
	if !slices.Equal(in, []string{"tkt_b", "tkt_a", "tkt_b"}) {
		t.Fatalf("caller's slice was modified: %v", in)
	}
	if got := CanonicalTicketIDs(nil); len(got) != 0 {
		t.Fatalf("nil: got %v", got)
	}
}

func TestCheckRefundable(t *testing.T) {
	for st, want := range map[string]string{
		orders.Paid: "", orders.PartiallyRefunded: "",
		orders.Pending: apperr.InvalidOrderState, orders.Cancelled: apperr.InvalidOrderState,
		orders.Expired: apperr.InvalidOrderState, orders.Refunded: apperr.InvalidOrderState,
	} {
		if got := code(CheckRefundable(st)); got != want {
			t.Errorf("%s: %q, want %q", st, got, want)
		}
	}
}

func TestCheckTicketsOfOrder(t *testing.T) {
	valid := RefundTicket{ID: "tkt_a", Status: orders.TicketValid}
	void := RefundTicket{ID: "tkt_b", Status: orders.TicketVoid}
	cases := []struct {
		name  string
		req   []string
		found []RefundTicket
		want  string
	}{
		{"none requested", nil, nil, apperr.Validation},
		{"one not of this order", []string{"tkt_a", "tkt_x"}, []RefundTicket{valid}, apperr.Validation},
		{"all of this order, whatever their state", []string{"tkt_a", "tkt_b"}, []RefundTicket{valid, void}, ""},
	}
	for _, c := range cases {
		if got := code(CheckTicketsOfOrder(c.req, c.found)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestCheckTicketStates(t *testing.T) {
	valid := RefundTicket{ID: "tkt_a", Status: orders.TicketValid}
	valid2 := RefundTicket{ID: "tkt_b", Status: orders.TicketValid}
	void := RefundTicket{ID: "tkt_b", Status: orders.TicketVoid}
	in := RefundTicket{ID: "tkt_b", Status: orders.TicketCheckedIn}
	cases := []struct {
		name  string
		found []RefundTicket
		want  string
	}{
		{"already void", []RefundTicket{valid, void}, apperr.AlreadyRefunded},
		{"checked in", []RefundTicket{valid, in}, apperr.TicketCheckedIn},
		{"all valid", []RefundTicket{valid, valid2}, ""},
	}
	for _, c := range cases {
		if got := code(CheckTicketStates(c.found)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// "A refund returns each ticket's price_paid_cents + tax_cents. Fees are not refunded."
// "Cancelling an event refunds everything paid, fees included." (T32)
func TestRefundForKeepsOrReturnsTheFee(t *testing.T) {
	tk := RefundTicket{ID: "a", TicketTypeID: "tt_1", PricePaidCents: 2500, FeeCents: 300, TaxCents: 364}
	if got := RefundFor(tk, FeesKept); got != 2864 {
		t.Fatalf("refund %d, want 2864", got)
	}
	if got := RefundFor(tk, FeesReturned); got != 3164 {
		t.Fatalf("event cancel %d, want 3164", got)
	}
	comp := RefundTicket{ID: "c", TicketTypeID: "tt_1"}
	if RefundFor(comp, FeesReturned) != 0 {
		t.Fatal("a comp ticket is paid back nothing")
	}
}

// "A refund's amount_cents is the sum of its tickets' refunded_cents."
func TestRefundAmountsAndUnits(t *testing.T) {
	ts := []RefundTicket{
		{ID: "a", TicketTypeID: "tt_1", PricePaidCents: 1000, FeeCents: 200, TaxCents: 156},
		{ID: "b", TicketTypeID: "tt_2", PricePaidCents: 250},
		{ID: "c", TicketTypeID: "tt_1", PricePaidCents: 1000, FeeCents: 200, TaxCents: 156},
	}
	each, sum := RefundAmounts(ts, FeesKept)
	if !slices.Equal(each, []int64{1156, 250, 1156}) || sum != 2562 {
		t.Fatalf("refund: %v %d", each, sum)
	}
	each, sum = RefundAmounts(ts, FeesReturned)
	if !slices.Equal(each, []int64{1356, 250, 1356}) || sum != 2962 {
		t.Fatalf("event cancel: %v %d", each, sum)
	}
	if got := UnitsByTicketType(ts); got["tt_1"] != 2 || got["tt_2"] != 1 || len(got) != 2 {
		t.Fatalf("units %v", got)
	}
}

func TestStatusAfterRefund(t *testing.T) {
	if got := StatusAfterRefund(0); got != orders.Refunded {
		t.Fatalf("0 left: %s", got)
	}
	if got := StatusAfterRefund(2); got != orders.PartiallyRefunded {
		t.Fatalf("2 left: %s", got)
	}
}

func TestNewLedgerSummary(t *testing.T) {
	want := LedgerSummary{GrossCents: 3000, RefundedCents: 1000, NetCents: 2000, FeesCents: 400, TaxCents: 156}
	if got := NewLedgerSummary(3000, 1000, 400, 156); got != want {
		t.Fatalf("got %+v", got)
	}
}
