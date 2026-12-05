package events

import (
	"context"
	"errors"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

var errNoRows = errors.New("not found")

// Store is what the events service needs from storage. Every method that reaches an
// event through an org route takes orgID and filters by it in SQL (T2).
type Store interface {
	EventInOrg(ctx context.Context, q db.Q, orgID, eventID string) (Event, error)            // errNoRows
	TicketTypeInEvent(ctx context.Context, q db.Q, eventID, ttID string) (TicketType, error) // errNoRows
	LockTicketTypes(ctx context.Context, q db.Q, eventID string, sortedIDs []string) ([]TicketType, error)
	AddCounters(ctx context.Context, q db.Q, ttID string, dSold, dHeld int) error

	InsertEvent(ctx context.Context, q db.Q, e Event) (Event, error)
	LockEvent(ctx context.Context, q db.Q, orgID, eventID string) (Event, error) // errNoRows
	UpdateEvent(ctx context.Context, q db.Q, orgID string, e Event) (Event, error)
	OrgEvents(ctx context.Context, q db.Q, orgID string, after int64, limit int) ([]Event, error)
	// PublishedEvents lists published events, of one org when orgSlug is not nil.
	PublishedEvents(ctx context.Context, q db.Q, orgSlug *string, after int64, limit int) ([]Event, error)
	PublishedEvent(ctx context.Context, q db.Q, eventID string) (Event, error) // errNoRows
	HasTicketTypes(ctx context.Context, q db.Q, eventID string) (bool, error)  // eventID came from LockEvent (org-scoped)
	// TicketTypesOf returns the ticket types of the given (already scoped) events, oldest first.
	TicketTypesOf(ctx context.Context, q db.Q, eventIDs []string) ([]TicketType, error)
	InsertTicketType(ctx context.Context, q db.Q, orgID string, t TicketType) (TicketType, error) // errNoRows
	UpdateTicketType(ctx context.Context, q db.Q, orgID string, t TicketType) (TicketType, error)
}
