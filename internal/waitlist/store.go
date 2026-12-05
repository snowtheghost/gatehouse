package waitlist

import (
	"context"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// Store is what the waitlist service needs from storage.
type Store interface {
	// PopFirst removes the oldest entry for the ticket type and returns its user id,
	// or ok=false when the list is empty.
	PopFirst(ctx context.Context, q db.Q, ttID string) (userID string, ok bool, err error)
	// EventStatus returns the status of the ticket type's event.
	EventStatus(ctx context.Context, q db.Q, ttID string) (string, error)
}
