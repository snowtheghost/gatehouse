package payments

// The rules for refunds (spec "Refunds"). No SQL, no HTTP.

import (
	"slices"

	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
)

// Refund is one refund of some tickets of an order: the "refund" of
// POST /api/orgs/{orgId}/orders/{orderId}/refunds.
type Refund struct {
	ID          string     `json:"id"`
	OrderID     string     `json:"order_id"`
	AmountCents int64      `json:"amount_cents"`
	TicketIDs   []string   `json:"ticket_ids"`
	CreatedAt   clock.Time `json:"created_at"`
}

// RefundTicket is what a refund needs of a ticket: its status and what it cost (fixed when
// its order was created).
type RefundTicket struct {
	ID             string
	TicketTypeID   string
	Status         string
	PricePaidCents int64
	FeeCents       int64
	TaxCents       int64
	Seat           *string // the seat label; nil for an unseated ticket type (Addendum B)
}

// Whether a refund pays back the fee (Addendum B "Refunds"). Every caller names one.
const (
	FeesKept     = false // a refund (POST .../refunds): "Fees are not refunded"
	FeesReturned = true  // cancelling an event: "refunds everything paid, fees included"
)

// CanonicalTicketIDs returns the requested ticket ids sorted, without repeats, so the order
// and repeats of the ids never make two requests different (idempotency).
func CanonicalTicketIDs(ticketIDs []string) []string {
	out := slices.Clone(ticketIDs)
	slices.Sort(out)
	return slices.Compact(out)
}

// CheckRefundable: only a paid or partially_refunded order can be refunded, else 409
// invalid_order_state.
func CheckRefundable(orderStatus string) error {
	if orderStatus != orders.Paid && orderStatus != orders.PartiallyRefunded {
		return apperr.New(apperr.InvalidOrderState, "only a paid or partially refunded order can be refunded")
	}
	return nil
}

// CheckTicketsOfOrder runs on the requested ids (canonical) and the tickets of the order
// found among them: 400 unless at least one id is given and every one is a ticket of this
// order. Any failure refunds nothing.
func CheckTicketsOfOrder(requested []string, found []RefundTicket) error {
	if len(requested) == 0 {
		return apperr.Invalid("ticket_ids must name at least one ticket")
	}
	if len(found) != len(requested) {
		return apperr.Invalid("every ticket in ticket_ids must be a ticket of this order")
	}
	return nil
}

// CheckTicketStates runs on the tickets of the order found, LOCKED: 409 already_refunded for
// a void ticket, 409 ticket_checked_in for a checked-in one. Any failure refunds nothing.
func CheckTicketStates(found []RefundTicket) error {
	for _, t := range found {
		switch t.Status {
		case orders.TicketVoid:
			return apperr.New(apperr.AlreadyRefunded, "ticket %s is already refunded", t.ID)
		case orders.TicketCheckedIn:
			return apperr.New(apperr.TicketCheckedIn, "ticket %s is checked in", t.ID)
		}
	}
	return nil
}

// RefundFor is what ticket t is paid back: price_paid_cents + tax_cents, plus fee_cents only
// when the fee is returned (an event cancel). A comp ticket cost nothing and gets nothing.
func RefundFor(t RefundTicket, returnFee bool) int64 {
	amount := t.PricePaidCents + t.TaxCents
	if returnFee {
		amount += t.FeeCents
	}
	return amount
}

// RefundAmounts is each ticket's refunded_cents (in the order given) and their sum, the
// refund's amount_cents.
func RefundAmounts(tickets []RefundTicket, returnFee bool) (each []int64, sum int64) {
	each = make([]int64, len(tickets))
	for i, t := range tickets {
		each[i] = RefundFor(t, returnFee)
		sum += each[i]
	}
	return each, sum
}

// UnitsByTicketType counts the tickets per ticket type: the units a refund releases.
func UnitsByTicketType(tickets []RefundTicket) map[string]int {
	out := map[string]int{}
	for _, t := range tickets {
		out[t.TicketTypeID]++
	}
	return out
}

// SeatsByTicketType is the seats of tickets, by ticket type: the seats a refund frees.
// Tickets of unseated types have none.
func SeatsByTicketType(tickets []RefundTicket) map[string][]string {
	out := map[string][]string{}
	for _, t := range tickets {
		if t.Seat != nil {
			out[t.TicketTypeID] = append(out[t.TicketTypeID], *t.Seat)
		}
	}
	return out
}

// StatusAfterRefund: the order is refunded when none of its tickets is left unvoided,
// otherwise partially_refunded.
func StatusAfterRefund(unvoided int) string {
	if unvoided == 0 {
		return orders.Refunded
	}
	return orders.PartiallyRefunded
}
