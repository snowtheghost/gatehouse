package events

import (
	"context"
	"errors"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

var errNoRows = errors.New("not found")

// Store is what the events service needs from storage.
type Store interface {
	EventInOrg(ctx context.Context, q db.Q, orgID, eventID string) (Event, error)            // errNoRows
	TicketTypeInEvent(ctx context.Context, q db.Q, eventID, ttID string) (TicketType, error) // errNoRows
	LockTicketTypes(ctx context.Context, q db.Q, sortedIDs []string) ([]TicketType, error)
	AddCounters(ctx context.Context, q db.Q, ttID string, dSold, dHeld int) error
}
