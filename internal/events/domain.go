// Package events is events and ticket types, including the inventory counters.
// Piece 1 provides the entities, the scoped loaders and the ticket-type lock; piece 3 adds
// the routes and rules (time zones, publish, PATCH).
package events

import "github.com/snowtheghost/gatehouse/internal/platform/clock"

// Event statuses.
const (
	Draft     = "draft"
	Published = "published"
	Cancelled = "cancelled"
)

// Event is an org's event. CoverURL is null when there is no cover.
type Event struct {
	Seq           int64      `json:"-"`
	ID            string     `json:"id"`
	OrgID         string     `json:"org_id"`
	Title         string     `json:"title"`
	Description   string     `json:"description"`
	Timezone      string     `json:"timezone"`
	StartsAtLocal string     `json:"starts_at_local"`
	EndsAtLocal   string     `json:"ends_at_local"`
	StartsAt      clock.Time `json:"starts_at"`
	EndsAt        clock.Time `json:"ends_at"`
	Status        string     `json:"status"`
	CoverURL      *string    `json:"cover_url"`
	CreatedAt     clock.Time `json:"created_at"`
}

// TicketType is a kind of ticket for an event.
//
// Inventory counters (only ever changed while holding this row's lock, see LockTicketTypes):
//   - Held: units in pending orders. Order created: Held += n. Paid: Held -= n, Sold += n.
//   - Sold: units in issued, non-void tickets (paid orders and CSV comps).
//   - Remaining = Quantity - Sold - Held; the DB rejects Sold + Held > Quantity.
//   - Inventory only comes back through waitlist.Service.Release.
type TicketType struct {
	Seq         int64       `json:"-"`
	ID          string      `json:"id"`
	EventID     string      `json:"event_id"`
	OrgID       string      `json:"-"` // the event's org, for scoping and emits
	Name        string      `json:"name"`
	PriceCents  int64       `json:"price_cents"`
	Quantity    int         `json:"quantity"`
	MaxPerOrder int         `json:"max_per_order"`
	SalesStart  *clock.Time `json:"sales_start"`
	SalesEnd    *clock.Time `json:"sales_end"`
	Remaining   int         `json:"remaining"`
	Sold        int         `json:"-"`
	Held        int         `json:"-"`
	CreatedAt   clock.Time  `json:"created_at"`
}

// Counter names the inventory counter a change applies to.
type Counter int

const (
	FromHeld Counter = iota // units in pending orders
	FromSold                // units in issued tickets
)
