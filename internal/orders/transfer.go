package orders

// The rules of ticket transfers (Addendum B, section 4). No SQL, no HTTP.

import (
	"strings"
	"time"

	"github.com/snowtheghost/gatehouse/internal/identity"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

// MaxTransfers is "A ticket can be transferred at most 3 times".
const MaxTransfers = 3

// TransferEvent is what a transfer needs of the ticket's event, read under its row lock.
type TransferEvent struct {
	OrgID    string
	Status   string // draft, published or cancelled
	StartsAt time.Time
}

// HeldBy reports whether email is t's current holder: holder_email matched ignoring case
// ("the authenticated user whose email matches the ticket's holder_email, ignoring case").
// The store's holder-scoped queries apply the same rule in SQL with lower().
func HeldBy(t Ticket, email string) bool {
	return strings.ToLower(t.HolderEmail) == strings.ToLower(email)
}

// WithoutCode is t without its code: its JSON has no code key (D32, D34).
func (t Ticket) WithoutCode() Ticket {
	t.Code = ""
	return t
}

// BuyerView is the buyer's own view of their order's tickets: every ticket, with its
// holder_email, but without the code of any ticket someone else now holds (T29, D32).
// Codes are hidden unless the buyer holds the ticket, never the other way round.
func BuyerView(tickets []Ticket, buyerEmail string) []Ticket {
	out := make([]Ticket, len(tickets))
	for i, t := range tickets {
		if !HeldBy(t, buyerEmail) {
			t = t.WithoutCode()
		}
		out[i] = t
	}
	return out
}

// CheckTransfer is every rule of a transfer of t (locked, held by the caller) to toEmail at
// now, in Wren's order (D31): 400 for a bad address or the holder's own, then 409
// ticket_void, ticket_checked_in, transfer_closed (event not published, or started) and
// transfer_limit_reached. toEmail is checked as sent: it is stored as sent (D32).
func CheckTransfer(t Ticket, ev TransferEvent, toEmail string, now time.Time) error {
	if !identity.ValidEmail(toEmail) {
		return apperr.Invalid("to_email must be a valid email address")
	}
	if HeldBy(t, toEmail) {
		return apperr.Invalid("to_email must be different from the current holder's email")
	}
	switch t.Status {
	case TicketVoid:
		return apperr.New(apperr.TicketVoid, "ticket is void")
	case TicketCheckedIn:
		return apperr.New(apperr.TicketCheckedIn, "ticket is checked in")
	}
	if ev.Status != "published" || !now.Before(ev.StartsAt) {
		return apperr.New(apperr.TransferClosed, "transfers are closed for this event")
	}
	if t.TransferCount >= MaxTransfers {
		return apperr.New(apperr.TransferLimitReached, "this ticket has been transferred %d times already", MaxTransfers)
	}
	return nil
}
