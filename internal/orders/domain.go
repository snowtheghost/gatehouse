// Package orders is orders, their items and the tickets they issue. Piece 1 provides the
// entities, the scoped loaders and the waitlist-promotion order; pieces 4 and 5 add the
// routes (create with idempotency, pay, cancel, expiry worker).
package orders

import "github.com/snowtheghost/gatehouse/internal/platform/clock"

// Order statuses.
const (
	Pending           = "pending"
	Paid              = "paid"
	Cancelled         = "cancelled"
	Expired           = "expired"
	PartiallyRefunded = "partially_refunded"
	Refunded          = "refunded"
)

// Ticket statuses.
const (
	TicketValid     = "valid"
	TicketVoid      = "void"
	TicketCheckedIn = "checked_in"
)

type Order struct {
	Seq        int64       `json:"-"`
	ID         string      `json:"id"`
	EventID    string      `json:"event_id"`
	UserID     string      `json:"user_id"`
	OrgID      string      `json:"-"`
	Status     string      `json:"status"`
	TotalCents int64       `json:"total_cents"`
	ExpiresAt  *clock.Time `json:"expires_at"`
	CardLast4  *string     `json:"card_last4"`
	Items      []Item      `json:"items"`
	CreatedAt  clock.Time  `json:"created_at"`
}

type Item struct {
	TicketTypeID   string `json:"ticket_type_id"`
	Quantity       int    `json:"quantity"`
	UnitPriceCents int64  `json:"unit_price_cents"`
}

// Ticket is an issued ticket. Code is shown to the buyer and to the org; webhooks.Emit
// strips it from every webhook (T17).
type Ticket struct {
	Seq          int64       `json:"-"`
	ID           string      `json:"id"`
	OrderID      *string     `json:"order_id"` // null for complimentary (CSV-imported) tickets
	EventID      string      `json:"event_id"`
	TicketTypeID string      `json:"ticket_type_id"`
	HolderEmail  string      `json:"holder_email"`
	HolderName   string      `json:"holder_name"`
	Code         string      `json:"code"`
	Status       string      `json:"status"`
	PriceCents   int64       `json:"price_cents"`
	CheckedInAt  *clock.Time `json:"checked_in_at"`
	CreatedAt    clock.Time  `json:"created_at"`
}

// Access says how a caller can see an order (from OrderVisibleTo).
type Access struct {
	Buyer  bool // the caller placed the order: may pay or cancel it
	Member bool // the caller is owner or staff of the event's org: may view it only
}
