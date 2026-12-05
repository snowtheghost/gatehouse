package waitlist

import (
	"context"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// Store is what the waitlist service needs from storage. An entry belongs to the user on
// it: every method that reads or changes one takes the caller's user id, and the ones
// reached through a route also take the path's event id, checked in the SQL (T2).
type Store interface {
	// PopFirst removes the oldest entry for the ticket type and returns its user id,
	// or ok=false when the list is empty.
	PopFirst(ctx context.Context, q db.Q, ttID string) (userID string, ok bool, err error)
	// EventStatus returns the status of the ticket type's event.
	EventStatus(ctx context.Context, q db.Q, ttID string) (string, error)
	// Insert puts userID at the back of ttID's list; joined=false when already on it.
	Insert(ctx context.Context, q db.Q, ttID, userID string) (joined bool, err error)
	// Position is userID's place on ttID's list (ttID must be eventID's), ok=false when
	// they are not on it.
	Position(ctx context.Context, q db.Q, eventID, ttID, userID string) (pos int, ok bool, err error)
	// Delete takes userID off ttID's list (ttID must be eventID's), ok=false when they
	// were not on it.
	Delete(ctx context.Context, q db.Q, eventID, ttID, userID string) (ok bool, err error)
}
