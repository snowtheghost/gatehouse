package orders

import (
	"context"
	"errors"
	"time"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

var errNoRows = errors.New("not found")

// Store is what the orders service needs from storage.
type Store interface {
	OrderInOrg(ctx context.Context, q db.Q, orgID, orderID string) (Order, error)              // errNoRows
	OrderVisibleTo(ctx context.Context, q db.Q, userID, orderID string) (Order, Access, error) // errNoRows
	Items(ctx context.Context, q db.Q, orderID string) ([]Item, error)
	TicketInOrder(ctx context.Context, q db.Q, orderID, ticketID string) (Ticket, error) // errNoRows
	InsertOrder(ctx context.Context, q db.Q, o Order, paidAt *time.Time) (Order, error)
	InsertItem(ctx context.Context, q db.Q, orderID string, it Item) error
	// IssueTickets issues n tickets for one order line, held by the buyer (email and name).
	IssueTickets(ctx context.Context, q db.Q, o Order, it Item, codes, ids []string) ([]Ticket, error)
}
