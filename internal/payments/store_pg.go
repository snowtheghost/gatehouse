package payments

import (
	"context"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// PG is the Postgres Store.
type PG struct{}

// InsertLedger: the ledger table is append-only (T3): its trigger refuses every UPDATE,
// DELETE and TRUNCATE.
func (PG) InsertLedger(ctx context.Context, q db.Q, id, orgID, orderID, entryType string, amountCents int64) error {
	_, err := q.Exec(ctx, `INSERT INTO ledger (id, org_id, order_id, type, amount_cents) VALUES ($1, $2, $3, $4, $5)`,
		id, orgID, orderID, entryType, amountCents)
	return err
}
