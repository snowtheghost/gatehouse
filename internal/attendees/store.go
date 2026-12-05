package attendees

import (
	"context"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// Store is what the attendees service needs from storage. Every method takes the org and
// filters by it in SQL (T2).
type Store interface {
	// TicketTypeIDs returns the ids of the event's ticket types.
	TicketTypeIDs(ctx context.Context, q db.Q, orgID, eventID string) ([]string, error)
	// InsertComps issues the complimentary tickets, in order.
	InsertComps(ctx context.Context, q db.Q, orgID, eventID string, comps []Comp) error
	// Attendees returns every ticket of the event in every status, oldest first.
	Attendees(ctx context.Context, q db.Q, orgID, eventID string) ([]Attendee, error)
}
