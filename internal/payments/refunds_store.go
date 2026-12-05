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
	// LockTickets locks the tickets of orderID among ticketIDs, in ascending id order.
	LockTickets(ctx context.Context, q db.Q, orgID, orderID string, ticketIDs []string) ([]RefundTicket, error)
	// LockUnvoidedTickets locks every ticket of orderID that is not void, in ascending id order.
	LockUnvoidedTickets(ctx context.Context, q db.Q, orgID, orderID string) ([]RefundTicket, error)
	// InsertRefund stores r and returns its created_at.
	InsertRefund(ctx context.Context, q db.Q, orgID string, r Refund) (Refund, error)
	// VoidTickets voids the not-yet-void tickets among ticketIDs of orderID for refundID and
	// returns how many it voided.
	VoidTickets(ctx context.Context, q db.Q, orgID, orderID, refundID string, ticketIDs []string) (int, error)
	CountUnvoidedTickets(ctx context.Context, q db.Q, orgID, orderID string) (int, error)
	SetOrderStatus(ctx context.Context, q db.Q, orgID, orderID, status string) error
	// InsertRefundEntry appends the refund's one ledger entry (the ledger is append-only, T3).
	InsertRefundEntry(ctx context.Context, q db.Q, orgID, entryID string, r Refund) error
	// LedgerPage lists orgID's entries oldest first: up to limit with seq > after.
	LedgerPage(ctx context.Context, q db.Q, orgID string, after int64, limit int) ([]LedgerEntry, error)
	// LedgerSums is the sum of orgID's payment entries and of its refund entries.
	LedgerSums(ctx context.Context, q db.Q, orgID string) (gross, refunded int64, err error)
}
