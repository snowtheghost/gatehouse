package payments

// The ledger view (spec "Ledger"). No SQL, no HTTP. Entries are append-only: the ledger
// table's trigger rejects every UPDATE, DELETE and TRUNCATE, and AppendLedger is the only
// write (T3).

import "github.com/snowtheghost/gatehouse/internal/platform/clock"

// LedgerEntry is one item of GET /api/orgs/{orgId}/ledger.
type LedgerEntry struct {
	Seq         int64      `json:"-"`
	ID          string     `json:"id"`
	OrderID     string     `json:"order_id"`
	Type        string     `json:"type"`
	AmountCents int64      `json:"amount_cents"`
	CreatedAt   clock.Time `json:"created_at"`
}

// LedgerSummary covers the whole org, whatever page is returned.
type LedgerSummary struct {
	GrossCents    int64 `json:"gross_cents"`
	RefundedCents int64 `json:"refunded_cents"`
	NetCents      int64 `json:"net_cents"`
}

// NewLedgerSummary: gross is the sum of all payment entries, refunded the sum of all refund
// entries, net = gross - refunded.
func NewLedgerSummary(gross, refunded int64) LedgerSummary {
	return LedgerSummary{GrossCents: gross, RefundedCents: refunded, NetCents: gross - refunded}
}
