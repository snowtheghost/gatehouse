package checkin

import (
	"context"
	"errors"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

var errNoRows = errors.New("not found")

// Store is what the check-in service needs from storage. Every method is scoped to one
// event of one org in its SQL (T2).
type Store interface {
	// CheckIn moves the valid ticket with code to checked_in in one conditional UPDATE and
	// returns it; errNoRows when no valid ticket matched.
	CheckIn(ctx context.Context, q db.Q, orgID, eventID, code string) (Ticket, error)
	// StatusByCode returns the status of the ticket with code; errNoRows when there is none.
	StatusByCode(ctx context.Context, q db.Q, orgID, eventID, code string) (string, error)
	// Attendees returns up to limit tickets with seq > after, oldest first, every status;
	// pattern is an ILIKE pattern on holder name or email, "" for all.
	Attendees(ctx context.Context, q db.Q, orgID, eventID, pattern string, after int64, limit int) ([]Ticket, error)
}
