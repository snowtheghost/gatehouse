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
	// IssueTickets issues n tickets for one order line, held by the buyer (email and name),
	// with seats[i] as ticket i's seat (seats is nil for an unseated type: seat null).
	IssueTickets(ctx context.Context, q db.Q, o Order, it Item, codes, ids, seats []string) ([]Ticket, error)

	// CommitAsync lets tx's commit return before its WAL reaches disk (SET LOCAL: this
	// transaction only). Create calls it only for a pending hold (MayCommitAsync).
	CommitAsync(ctx context.Context, q db.Q) error

	// LockPublishedEvent returns the event if it is published, holding its row FOR SHARE
	// until tx ends; errNoRows otherwise.
	LockPublishedEvent(ctx context.Context, q db.Q, eventID string) (EventRef, error)
	// MarkPaid and MarkCancelled move buyerID's order from pending to paid (keeping the
	// card's last four digits) or cancelled, only while its hold lasts, and return it;
	// errNoRows when it is not pending or its expires_at has passed.
	MarkPaid(ctx context.Context, q db.Q, buyerID, orderID, cardLast4 string) (Order, error)
	MarkCancelled(ctx context.Context, q db.Q, buyerID, orderID string) (Order, error)
	// ClaimExpired moves one pending order past its expires_at to expired (skipping orders
	// another transaction holds) and returns it; errNoRows when there is none.
	ClaimExpired(ctx context.Context, q db.Q) (Order, error)
	Tickets(ctx context.Context, q db.Q, orderID string) ([]Ticket, error)
	// ItemsOf returns the items of the given (already scoped) orders, by order id.
	ItemsOf(ctx context.Context, q db.Q, orderIDs []string) (map[string][]Item, error)
	// Lists, oldest first: up to limit rows with seq > after.
	BuyerOrders(ctx context.Context, q db.Q, userID string, after int64, limit int) ([]Order, error)
	// OrgOrders lists orgID's orders for every event when all, else only for events with no
	// team or a team in covered (Addendum A: the caller's teams.Scope).
	OrgOrders(ctx context.Context, q db.Q, orgID string, all bool, covered []string, after int64, limit int) ([]Order, error)
	HolderTickets(ctx context.Context, q db.Q, email string, after int64, limit int) ([]Ticket, error)
	// TicketsOf returns the tickets of the given (already scoped) orders, by order id.
	TicketsOf(ctx context.Context, q db.Q, orderIDs []string) (map[string][]Ticket, error)

	// Transfers (Addendum B). TicketHeldBy and LockTicketHeldBy find a ticket only while
	// email is its holder (lower() on both sides); errNoRows otherwise.
	TicketHeldBy(ctx context.Context, q db.Q, email, ticketID string) (Ticket, error)
	// ShareTransferEvent holds the event row FOR SHARE until tx ends, in any status.
	ShareTransferEvent(ctx context.Context, q db.Q, eventID string) (TransferEvent, error)
	// LockTicketHeldBy holds the ticket row FOR UPDATE until tx ends.
	LockTicketHeldBy(ctx context.Context, q db.Q, orgID, eventID, ticketID, email string) (Ticket, error)
	// MoveTicket gives the locked, valid ticket to toEmail with a new code and one more
	// transfer, and returns it; errNoRows if it is no longer valid or at the limit.
	MoveTicket(ctx context.Context, q db.Q, orgID, ticketID, toEmail, code string) (Ticket, error)
}
