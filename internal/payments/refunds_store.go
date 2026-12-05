package payments

import (
	"context"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// RefundStore is what refunds and the ledger view need from storage. Every method takes
// the org id and filters by it in SQL (T2).
type RefundStore interface {
	// LockOrderStatus locks orderID's row (FOR NO KEY UPDATE) if it is orgID's and returns its
	// status; found is false otherwise.
	LockOrderStatus(ctx context.Context, q db.Q, orgID, orderID string) (status string, found bool, err error)
	// LockMemberRole holds userID's membership of orgID FOR SHARE until the transaction ends
	// and returns its role; found is false when userID is no longer a member.
	LockMemberRole(ctx context.Context, q db.Q, orgID, userID string) (role string, found bool, err error)
	// LockTickets locks the tickets of orderID among ticketIDs, in ascending id order.
	LockTickets(ctx context.Context, q db.Q, orgID, orderID string, ticketIDs []string) ([]RefundTicket, error)
	// LockUnvoidedTickets locks every ticket of orderID that is not void, in ascending id order.
	LockUnvoidedTickets(ctx context.Context, q db.Q, orgID, orderID string) ([]RefundTicket, error)
	// InsertRefund stores r and returns its created_at.
	InsertRefund(ctx context.Context, q db.Q, orgID string, r Refund) (Refund, error)
	// VoidTickets voids the not-yet-void tickets among ticketIDs of orderID for refundID,
	// recording refunded[i] as the refunded_cents of ticketIDs[i], and returns how many it voided.
	VoidTickets(ctx context.Context, q db.Q, orgID, orderID, refundID string, ticketIDs []string, refunded []int64) (int, error)
	CountUnvoidedTickets(ctx context.Context, q db.Q, orgID, orderID string) (int, error)
	SetOrderStatus(ctx context.Context, q db.Q, orgID, orderID, status string) error
	// LedgerPage lists orgID's entries oldest first: up to limit with seq > after. all is
	// false for a lead: then only entries whose order's event has a team in led.
	LedgerPage(ctx context.Context, q db.Q, orgID string, all bool, led []string, after int64, limit int) ([]LedgerEntry, error)
	// LedgerSums is the sum of the payment entries and of the refund entries LedgerPage
	// lists, over all its pages (the same filter), and the fees and tax charged and not
	// refunded on the tickets of the same events (D28).
	LedgerSums(ctx context.Context, q db.Q, orgID string, all bool, led []string) (gross, refunded, fees, tax int64, err error)
}
