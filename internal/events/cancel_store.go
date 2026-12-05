package events

import (
	"context"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// CancelStore is what the event cancel needs from storage: the orders, tickets and waitlist
// of one event. Every method takes the org id and filters by it in SQL (T2).
type CancelStore interface {
	// LockOrders locks every order of the event FOR UPDATE, in every status, in ascending
	// id order, and returns their ids.
	LockOrders(ctx context.Context, q db.Q, orgID, eventID string) ([]string, error)
	// CountOrders counts the event's orders (to see whether one appeared after LockOrders).
	CountOrders(ctx context.Context, q db.Q, orgID, eventID string) (int, error)
	// VoidTickets voids every ticket of the event that is not void yet and returns how many
	// it voided per ticket type.
	VoidTickets(ctx context.Context, q db.Q, orgID, eventID string) (map[string]int, error)
	// CancelPendingOrders moves every pending order of the event to cancelled and returns
	// the units they held per ticket type.
	CancelPendingOrders(ctx context.Context, q db.Q, orgID, eventID string) (map[string]int, error)
	// FreeSeats makes every seat of the event's ticket types available (Addendum B).
	FreeSeats(ctx context.Context, q db.Q, orgID, eventID string) error
	// ClearWaitlist removes every waitlist entry of the event's ticket types.
	ClearWaitlist(ctx context.Context, q db.Q, orgID, eventID string) error
}
