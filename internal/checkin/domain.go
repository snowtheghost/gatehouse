// Package checkin is check-in at the door and the attendee list (piece 9).
package checkin

import (
	"strings"

	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
)

// Ticket is a ticket as check-in, its webhook and the attendee list show it. It has no
// code: the code is the entry credential and appears only on the check-in response, which
// adds back the code the caller just sent (checkedIn in http.go); the webhook and the
// attendee list never carry it (T17).
type Ticket struct {
	Seq            int64       `json:"-"`
	ID             string      `json:"id"`
	OrderID        *string     `json:"order_id"` // null for complimentary (CSV-imported) tickets
	EventID        string      `json:"event_id"`
	TicketTypeID   string      `json:"ticket_type_id"`
	HolderEmail    string      `json:"holder_email"`
	HolderName     string      `json:"holder_name"`
	Status         string      `json:"status"`
	PricePaidCents int64       `json:"price_paid_cents"` // Addendum B: what it cost, fixed at order create
	FeeCents       int64       `json:"fee_cents"`
	TaxCents       int64       `json:"tax_cents"`
	RefundedCents  int64       `json:"refunded_cents"` // 0 until it is void (D27)
	Seat           *string     `json:"seat"`           // null for unseated ticket types (Addendum B)
	CheckedInAt    *clock.Time `json:"checked_in_at"`
	TransferCount  int         `json:"transfer_count"` // Addendum B: times it changed hands, 0 to 3
	CreatedAt      clock.Time  `json:"created_at"`
}

// ValidateCode: a check-in needs a non-empty code.
func ValidateCode(code string) error {
	if code == "" {
		return apperr.Invalid("code is required")
	}
	return nil
}

// Miss is the answer to a check-in that changed no ticket. found says whether the event
// has a ticket with that code at all; status is that ticket's current status.
func Miss(status string, found bool) error {
	switch {
	case !found:
		return apperr.NotFoundf("ticket")
	case status == orders.TicketVoid:
		return apperr.New(apperr.TicketVoid, "ticket is void")
	default:
		return apperr.New(apperr.AlreadyCheckedIn, "ticket is already checked in")
	}
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// SearchPattern turns ?q= into an ILIKE pattern (used with ESCAPE '\') that matches q as a
// substring, with %, _ and \ matched literally (T4).
func SearchPattern(q string) string { return "%" + likeEscaper.Replace(q) + "%" }
