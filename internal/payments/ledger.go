package payments

// Ledger entry types (spec "Ledger entry | org, order, type (payment or refund),
// amount_cents, created_at").
const (
	EntryPayment = "payment"
	EntryRefund  = "refund"
)
