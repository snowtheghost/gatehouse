package payments

import (
	"context"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// Store is what the payments service needs from storage.
type Store interface {
	// InsertLedger appends one ledger entry. There is no method to update or delete one.
	InsertLedger(ctx context.Context, q db.Q, id, orgID, orderID, entryType string, amountCents int64) error
}
