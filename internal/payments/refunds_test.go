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

func TestCheckTickets(t *testing.T) {
	valid := RefundTicket{ID: "tkt_a", Status: orders.TicketValid}
	valid2 := RefundTicket{ID: "tkt_b", Status: orders.TicketValid}
	void := RefundTicket{ID: "tkt_b", Status: orders.TicketVoid}
	in := RefundTicket{ID: "tkt_b", Status: orders.TicketCheckedIn}
	cases := []struct {
		name  string
		req   []string
		found []RefundTicket
		want  string
	}{
		{"none requested", nil, nil, apperr.Validation},
		{"one not of this order", []string{"tkt_a", "tkt_x"}, []RefundTicket{valid}, apperr.Validation},
		{"already void", []string{"tkt_a", "tkt_b"}, []RefundTicket{valid, void}, apperr.AlreadyRefunded},
		{"checked in", []string{"tkt_a", "tkt_b"}, []RefundTicket{valid, in}, apperr.TicketCheckedIn},
		{"all valid", []string{"tkt_a", "tkt_b"}, []RefundTicket{valid, valid2}, ""},
	}
	for _, c := range cases {
		if got := code(CheckTickets(c.req, c.found)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestRefundAmountAndUnits(t *testing.T) {
	ts := []RefundTicket{
		{ID: "a", TicketTypeID: "tt_1", PriceCents: 1000},
		{ID: "b", TicketTypeID: "tt_2", PriceCents: 250},
		{ID: "c", TicketTypeID: "tt_1", PriceCents: 1000},
	}
	if got := RefundAmount(ts); got != 2250 {
		t.Fatalf("amount %d", got)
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
	if got := NewLedgerSummary(3000, 1000); got != (LedgerSummary{GrossCents: 3000, RefundedCents: 1000, NetCents: 2000}) {
		t.Fatalf("got %+v", got)
	}
}
