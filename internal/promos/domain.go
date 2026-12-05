// Package promos is Addendum B's promo codes (piece B2): the three organizer routes, the
// rules a code must pass to be used on an order, and its redemptions. Orders call it inside
// their own transaction (Lookup before the idempotency claim, Claim after the ticket type
// locks, Record once the order row exists, Release when a pending order ends unpaid). No
// SQL and no HTTP in this file.
package promos

import (
	"slices"
	"strings"
	"time"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
)

// Discount types.
const (
	Percent = "percent"
	Amount  = "amount"
)

// Promo is a promo code of one event. Code is upper case. Only MaxRedemptions, EndsAt and
// Active ever change after create.
type Promo struct {
	Seq            int64       `json:"-"`
	ID             string      `json:"id"`
	EventID        string      `json:"event_id"`
	OrgID          string      `json:"-"`
	Code           string      `json:"code"`
	DiscountType   string      `json:"discount_type"`
	DiscountValue  int64       `json:"discount_value"`
	MaxRedemptions *int64      `json:"max_redemptions"` // nil: unlimited
	TicketTypeIDs  []string    `json:"ticket_type_ids"` // empty: every ticket type of the event
	StartsAt       *clock.Time `json:"starts_at"`
	EndsAt         *clock.Time `json:"ends_at"`
	Active         bool        `json:"active"`
	Redemptions    int64       `json:"redemptions"` // the count of its redemption rows
	CreatedAt      clock.Time  `json:"created_at"`
}

// Fields is the create body. Opt keeps absent and null apart (events.Opt).
type Fields struct {
	Code           events.Opt[string]   `json:"code"`
	DiscountType   events.Opt[string]   `json:"discount_type"`
	DiscountValue  events.Opt[int64]    `json:"discount_value"`
	MaxRedemptions events.Opt[int64]    `json:"max_redemptions"`
	TicketTypeIDs  events.Opt[[]string] `json:"ticket_type_ids"`
	StartsAt       events.Opt[string]   `json:"starts_at"`
	EndsAt         events.Opt[string]   `json:"ends_at"`
	Active         events.Opt[bool]     `json:"active"`
}

// Patch is the PATCH body: "Only max_redemptions, ends_at and active can change. Any other
// field returns 400" (the decoder refuses unknown fields).
type Patch struct {
	MaxRedemptions events.Opt[int64]  `json:"max_redemptions"`
	EndsAt         events.Opt[string] `json:"ends_at"`
	Active         events.Opt[bool]   `json:"active"`
}

// invalidMessage is the ONE message of invalid_promo_code: a missing code, an inactive one,
// one outside its window and one that fits no line all read the same, so the answer never
// tells whether a code exists (T35).
const invalidMessage = "this promo code cannot be used for this order"

// ErrInvalid is 400 invalid_promo_code.
func ErrInvalid() error { return apperr.New(apperr.InvalidPromoCode, invalidMessage) }

// NormalizeCode upper-cases a code and reports whether it has the shape of one: 4 to 32
// ASCII letters, digits and hyphens.
func NormalizeCode(s string) (string, bool) {
	if len(s) < 4 || len(s) > 32 {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return "", false
		}
	}
	return strings.ToUpper(s), true
}

// New builds a promo code from a create body: 400 validation_error for any field rule.
// eventTTs are the ids of every ticket type of the event; another event's ticket type (or
// an unknown id) in ticket_type_ids is 400.
func New(id, orgID, eventID string, f Fields, eventTTs []string) (Promo, error) {
	p := Promo{ID: id, OrgID: orgID, EventID: eventID, Active: true, TicketTypeIDs: []string{}}
	if f.Code.Value == nil {
		return p, apperr.Invalid("code is required")
	}
	code, ok := NormalizeCode(*f.Code.Value)
	if !ok {
		return p, apperr.Invalid("code must be 4 to 32 letters, digits and hyphens")
	}
	p.Code = code
	if f.DiscountType.Value == nil || (*f.DiscountType.Value != Percent && *f.DiscountType.Value != Amount) {
		return p, apperr.Invalid("discount_type must be percent or amount")
	}
	p.DiscountType = *f.DiscountType.Value
	if f.DiscountValue.Value == nil {
		return p, apperr.Invalid("discount_value is required")
	}
	p.DiscountValue = *f.DiscountValue.Value
	switch {
	case p.DiscountType == Percent && (p.DiscountValue < 1 || p.DiscountValue > 100):
		return p, apperr.Invalid("discount_value must be 1 to 100 for percent")
	case p.DiscountType == Amount && p.DiscountValue < 1:
		return p, apperr.Invalid("discount_value must be at least 1 for amount")
	}
	if err := checkMax(f.MaxRedemptions); err != nil {
		return p, err
	}
	p.MaxRedemptions = f.MaxRedemptions.Value
	for _, tt := range derefOr(f.TicketTypeIDs.Value) {
		if !slices.Contains(eventTTs, tt) {
			return p, apperr.Invalid("ticket_type_ids must be ticket types of this event")
		}
		if !slices.Contains(p.TicketTypeIDs, tt) { // a repeated id counts once
			p.TicketTypeIDs = append(p.TicketTypeIDs, tt)
		}
	}
	var err error
	if p.StartsAt, err = parseUTC(f.StartsAt, "starts_at"); err != nil {
		return p, err
	}
	if p.EndsAt, err = parseUTC(f.EndsAt, "ends_at"); err != nil {
		return p, err
	}
	if f.Active.Value != nil { // absent or null: the default, true
		p.Active = *f.Active.Value
	}
	return p, p.checkWindow()
}

// Apply returns p with the PATCH applied: 400 validation_error for a bad value. It does not
// check the redemptions (CheckMaxNotBelowUsed, under the promo row lock).
func (p Promo) Apply(f Patch) (Promo, error) {
	if f.MaxRedemptions.Set {
		if err := checkMax(f.MaxRedemptions); err != nil {
			return p, err
		}
		p.MaxRedemptions = f.MaxRedemptions.Value
	}
	if f.EndsAt.Set {
		end, err := parseUTC(f.EndsAt, "ends_at")
		if err != nil {
			return p, err
		}
		p.EndsAt = end
	}
	if f.Active.Set {
		if f.Active.Value == nil {
			return p, apperr.Invalid("active must be true or false")
		}
		p.Active = *f.Active.Value
	}
	return p, p.checkWindow()
}

// CheckMaxNotBelowUsed is 409 max_redemptions_below_used when the limit is under the
// current redemptions. Call it on the locked row.
func (p Promo) CheckMaxNotBelowUsed() error {
	if p.MaxRedemptions != nil && *p.MaxRedemptions < p.Redemptions {
		return apperr.New(apperr.MaxRedemptionsBelowUsed, "max_redemptions cannot go below the %d redemptions", p.Redemptions)
	}
	return nil
}

func checkMax(o events.Opt[int64]) error {
	if o.Value != nil && *o.Value < 1 {
		return apperr.Invalid("max_redemptions must be at least 1, or null for unlimited")
	}
	return nil
}

func (p Promo) checkWindow() error {
	if p.StartsAt != nil && p.EndsAt != nil && !p.EndsAt.After(p.StartsAt.Time) {
		return apperr.Invalid("ends_at must be after starts_at")
	}
	return nil
}

func derefOr(v *[]string) []string {
	if v == nil {
		return nil
	}
	return *v
}

// parseUTC reads an optional timestamp (RFC 3339, any offset, stored in UTC; null clears it),
// like the ticket types' sales bounds (S5).
func parseUTC(o events.Opt[string], name string) (*clock.Time, error) {
	if o.Value == nil {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339Nano, *o.Value)
	if err != nil {
		return nil, apperr.Invalid("%s must be a UTC timestamp like 2027-03-14T10:00:00Z", name)
	}
	ct := clock.T(t.UTC().Truncate(time.Microsecond))
	return &ct, nil
}

// Eligible reports whether the code discounts tickets of ttID.
func (p Promo) Eligible(ttID string) bool {
	return len(p.TicketTypeIDs) == 0 || slices.Contains(p.TicketTypeIDs, ttID)
}

// CheckUsable is the 400 step of using a code on an order for the ticket types ttIDs at now:
// the code must be active, inside its window (from starts_at, until ends_at), and apply to
// at least one of the order's ticket types. Every failure is the same invalid_promo_code.
func (p Promo) CheckUsable(ttIDs []string, now time.Time) error {
	if !p.Active || p.StartsAt != nil && now.Before(p.StartsAt.Time) || p.EndsAt != nil && !now.Before(p.EndsAt.Time) {
		return ErrInvalid()
	}
	for _, tt := range ttIDs {
		if p.Eligible(tt) {
			return nil
		}
	}
	return ErrInvalid()
}

// CheckRoom is 409 promo_code_exhausted when the code has reached max_redemptions. Call it
// on the locked row, whose Redemptions is exact.
func (p Promo) CheckRoom() error {
	if p.MaxRedemptions != nil && p.Redemptions >= *p.MaxRedemptions {
		return apperr.New(apperr.PromoCodeExhausted, "this promo code has no redemptions left")
	}
	return nil
}

// ErrAlreadyUsed is 409 promo_code_already_used.
func ErrAlreadyUsed() error {
	return apperr.New(apperr.PromoCodeAlreadyUsed, "you have already used this promo code")
}

// FillDiscounts sets discounts[id] to the per-ticket discount of every eligible ticket type
// in tts (by id), from its price. It is the one place order create's discounts map is
// filled (B1's PriceTicket subtracts it from the price; fees are never discounted).
func (p Promo) FillDiscounts(discounts map[string]int64, tts map[string]events.TicketType) {
	for id, tt := range tts {
		if p.Eligible(id) {
			discounts[id] = p.Discount(tt.PriceCents)
		}
	}
}

// Discount is the discount on ONE ticket of price priceCents of an eligible ticket type:
// floor(price x value / 100) for percent (integer division of non-negative int64s is the
// floor; price <= 100,000,000 and value <= 100 so it cannot overflow), min(value, price) for
// amount.
func (p Promo) Discount(priceCents int64) int64 {
	if p.DiscountType == Percent {
		return priceCents * p.DiscountValue / 100
	}
	return min(p.DiscountValue, priceCents)
}
