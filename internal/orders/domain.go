// Package orders is orders, their items and the tickets they issue. Piece 1 provides the
// entities, the scoped loaders and the waitlist-promotion order; pieces 4 and 5 add the
// routes (create with idempotency, pay, cancel, expiry worker).
package orders

import (
	"slices"
	"strings"
	"time"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
)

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

// Order is an order. Its money fields are sums over its tickets, fixed when it is created
// (Addendum B): total_cents = subtotal_cents - discount_cents + fees_cents + tax_cents.
type Order struct {
	Seq           int64       `json:"-"`
	ID            string      `json:"id"`
	EventID       string      `json:"event_id"`
	UserID        string      `json:"user_id"`
	OrgID         string      `json:"-"`
	Status        string      `json:"status"`
	SubtotalCents int64       `json:"subtotal_cents"` // ticket prices before discount
	DiscountCents int64       `json:"discount_cents"`
	FeesCents     int64       `json:"fees_cents"`
	TaxCents      int64       `json:"tax_cents"`
	TotalCents    int64       `json:"total_cents"`
	ExpiresAt     *clock.Time `json:"expires_at"`
	CardLast4     *string     `json:"card_last4"`
	Items         []Item      `json:"items"`
	CreatedAt     clock.Time  `json:"created_at"`
}

// Item is one order line. UnitPriceCents is the ticket type's price when the order was
// created; the Unit*Cents below it are what each of its tickets costs (PriceTicket), captured
// then and copied onto the tickets issued at payment, so they never change afterwards.
type Item struct {
	TicketTypeID       string `json:"ticket_type_id"`
	Quantity           int    `json:"quantity"`
	UnitPriceCents     int64  `json:"unit_price_cents"`
	UnitPricePaidCents int64  `json:"-"`
	UnitFeeCents       int64  `json:"-"`
	UnitTaxCents       int64  `json:"-"`
}

// TicketPrice is what one ticket costs (Addendum B "What a ticket costs").
type TicketPrice struct {
	PricePaid int64 // the ticket type's price minus any promo discount
	Fee       int64 // the ticket type's fee; promo codes never discount fees
	Tax       int64 // (PricePaid + Fee) x taxBps / 10,000, to the nearest cent, halves up
}

// PriceTicket prices ONE ticket. Tax is per ticket and in whole cents, never on an order
// total and never with floats (T34): (amount x bps + 5,000) / 10,000 in integers is the
// nearest cent with halves rounded up, since amount and bps are never negative. The largest
// product, (100,000,000 + 100,000,000) x 2,500, is far inside int64.
func PriceTicket(priceCents, discountCents, feeCents int64, taxBps int) TicketPrice {
	paid := priceCents - discountCents
	return TicketPrice{PricePaid: paid, Fee: feeCents, Tax: ((paid+feeCents)*int64(taxBps) + 5000) / 10000}
}

// Ticket is an issued ticket. Code is shown to its holder and to the org; webhooks.Emit
// strips it from every webhook (T17), and WithoutCode removes it from the views of anyone
// who no longer holds the ticket (T29, D32, D34).
type Ticket struct {
	Seq          int64   `json:"-"`
	ID           string  `json:"id"`
	OrderID      *string `json:"order_id"` // null for complimentary (CSV-imported) tickets
	EventID      string  `json:"event_id"`
	TicketTypeID string  `json:"ticket_type_id"`
	HolderEmail  string  `json:"holder_email"`
	HolderName   string  `json:"holder_name"`
	// Code is never empty in the database; it is "" only after WithoutCode, and omitempty
	// then leaves the key out entirely (D32: "no code key at all").
	Code           string      `json:"code,omitempty"`
	Status         string      `json:"status"`
	PricePaidCents int64       `json:"price_paid_cents"` // what it cost, fixed at order create (Addendum B)
	FeeCents       int64       `json:"fee_cents"`
	TaxCents       int64       `json:"tax_cents"`
	RefundedCents  int64       `json:"refunded_cents"` // 0 until it is void (D27)
	CheckedInAt    *clock.Time `json:"checked_in_at"`
	TransferCount  int         `json:"transfer_count"` // Addendum B: times it changed hands, 0 to 3
	CreatedAt      clock.Time  `json:"created_at"`
}

// EventRef is what an order needs of its event.
type EventRef struct {
	ID         string
	OrgID      string
	StartsAt   time.Time
	TaxRateBps int
}

// Access says how a caller can see an order (from OrderVisibleTo).
type Access struct {
	Buyer  bool    // the caller placed the order: may pay or cancel it
	Member bool    // the caller is owner or staff of the event's org: may view it only
	Role   string  // the caller's role in the event's org; "" when not a member
	TeamID *string // the team of the order's event; nil when it has none (Addendum A)
}

// The rules for creating an order (spec "Creating an order"). No SQL, no HTTP.

// Line is one requested order line: {ticket_type_id, quantity}.
type Line struct {
	TicketTypeID string `json:"ticket_type_id"`
	Quantity     int    `json:"quantity"`
}

// lineCap bounds a summed line so adding lines up can never overflow. It is above every
// max_per_order (1 to 1,000), so a capped line still fails with max_per_order_exceeded.
const lineCap = 1_000_000

// MergeLines checks the requested lines and returns the canonical request: lines for the
// same ticket type added together, sorted by ticket type id (so line order and splitting
// never make two requests different). It needs at least one line, each with a non-empty
// ticket type id and a positive quantity (400 validation_error otherwise).
func MergeLines(lines []Line) ([]Line, error) {
	if len(lines) == 0 {
		return nil, apperr.Invalid("items must have at least one line")
	}
	sum := map[string]int{}
	for _, l := range lines {
		if l.TicketTypeID == "" {
			return nil, apperr.Invalid("ticket_type_id is required")
		}
		if l.Quantity < 1 {
			return nil, apperr.Invalid("quantity must be a positive integer")
		}
		sum[l.TicketTypeID] = min(sum[l.TicketTypeID]+min(l.Quantity, lineCap), lineCap)
	}
	out := make([]Line, 0, len(sum))
	for id, q := range sum {
		out = append(out, Line{TicketTypeID: id, Quantity: q})
	}
	slices.SortFunc(out, func(a, b Line) int { return strings.Compare(a.TicketTypeID, b.TicketTypeID) })
	return out, nil
}

// CheckLines is the 400 step, run on the locked ticket types (by id): every line must be a
// ticket type of eventID and within its max_per_order.
func CheckLines(eventID string, lines []Line, tts map[string]events.TicketType) error {
	for _, l := range lines {
		tt, ok := tts[l.TicketTypeID]
		if !ok || tt.EventID != eventID {
			return apperr.Invalid("ticket_type_id is not a ticket type of this event")
		}
		if l.Quantity > tt.MaxPerOrder {
			return apperr.New(apperr.MaxPerOrderExceeded, "at most %d tickets of this type per order", tt.MaxPerOrder)
		}
	}
	return nil
}

// CanonicalCode is the promo code as it counts for idempotency: upper case (D25: save10
// and SAVE10 are one body), nil for none (absent or null).
func CanonicalCode(code *string) *string {
	if code == nil {
		return nil
	}
	up := strings.ToUpper(*code)
	return &up
}

// lineTypes is the ticket type ids of lines.
func lineTypes(lines []Line) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.TicketTypeID
	}
	return out
}

// SalesOpen reports whether tt is on sale at now: from sales_start (if set) until sales_end
// (if set), and never once the event has started.
func SalesOpen(tt events.TicketType, eventStart, now time.Time) bool {
	if tt.SalesStart != nil && now.Before(tt.SalesStart.Time) {
		return false
	}
	if tt.SalesEnd != nil && !now.Before(tt.SalesEnd.Time) {
		return false
	}
	return now.Before(eventStart)
}

// CheckOnSale is the first 409 step: every line must be on sale at now, else 409
// sales_closed (all or nothing).
func CheckOnSale(lines []Line, tts map[string]events.TicketType, eventStart, now time.Time) error {
	for _, l := range lines {
		if !SalesOpen(tts[l.TicketTypeID], eventStart, now) {
			return apperr.New(apperr.SalesClosed, "tickets of this type are not on sale")
		}
	}
	return nil
}

// CheckRemaining is the last 409 step, run on the LOCKED ticket types: every line needs at
// most its ticket type's remaining, else 409 sold_out and nothing is held (all or nothing).
// remaining already excludes units promoted to the waitlist (waitlist.Release keeps them
// held), so it is exactly what is on public sale.
func CheckRemaining(lines []Line, locked map[string]events.TicketType) error {
	for _, l := range lines {
		if locked[l.TicketTypeID].Remaining < l.Quantity {
			return apperr.New(apperr.SoldOut, "not enough tickets left")
		}
	}
	return nil
}

// MayCommitAsync reports whether the transaction that creates o may commit without waiting
// for its WAL to reach disk: only when o is a pending hold. A hold carries no money and no
// tickets; a crash that loses it loses its held units and its idempotency key with it (one
// transaction), so nothing is left inconsistent. A free order is paid with tickets at once
// and always waits for disk, like every other write (Wren 12:23).
func MayCommitAsync(o Order) bool { return o.Status == Pending }

// NewOrder builds the order for checked lines, every ticket priced through PriceTicket from
// its ticket type, its per-ticket discount (discounts, by ticket type id; empty without a
// promo code) and the event's tax rate. The order's sums are over its tickets. It is free
// only when total_cents is 0 (a ticket with price 0 but a fee is not free): then it is paid
// at once (tickets issued now, nothing held); otherwise it is pending and holds its units
// until now + hold.
func NewOrder(id, orgID, eventID, buyerID string, lines []Line, tts map[string]events.TicketType, discounts map[string]int64,
	taxBps int, now time.Time, hold time.Duration) Order {
	o := Order{ID: id, OrgID: orgID, EventID: eventID, UserID: buyerID, Items: make([]Item, len(lines))}
	for i, l := range lines {
		tt := tts[l.TicketTypeID]
		p := PriceTicket(tt.PriceCents, discounts[tt.ID], tt.FeeCents, taxBps)
		o.Items[i] = Item{TicketTypeID: l.TicketTypeID, Quantity: l.Quantity, UnitPriceCents: tt.PriceCents,
			UnitPricePaidCents: p.PricePaid, UnitFeeCents: p.Fee, UnitTaxCents: p.Tax}
		n := int64(l.Quantity)
		o.SubtotalCents += n * tt.PriceCents
		o.DiscountCents += n * (tt.PriceCents - p.PricePaid)
		o.FeesCents += n * p.Fee
		o.TaxCents += n * p.Tax
	}
	o.TotalCents = o.SubtotalCents - o.DiscountCents + o.FeesCents + o.TaxCents
	if o.TotalCents == 0 {
		o.Status = Paid
		return o
	}
	exp := clock.T(now.Add(hold))
	o.Status, o.ExpiresAt = Pending, &exp
	return o
}
