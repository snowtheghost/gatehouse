// Package events is events and ticket types, including the inventory counters.
// Piece 1 provides the entities, the scoped loaders and the ticket-type lock; piece 3 adds
// the routes and rules (time zones, publish, PATCH).
package events

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
	"github.com/snowtheghost/gatehouse/internal/teams"
)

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
	TeamID        *string    `json:"team_id"`      // null when the event belongs to no team (Addendum A)
	TaxRateBps    int        `json:"tax_rate_bps"` // Addendum B: tax on each ticket, in basis points
	CreatedAt     clock.Time `json:"created_at"`
}

// TicketType is a kind of ticket for an event.
//
// Inventory counters (only ever changed while holding this row's lock, see LockTicketTypes):
//   - Held: units in pending orders. Order created: Held += n. Paid: Held -= n, Sold += n.
//   - Sold: units in issued, non-void tickets (paid orders and CSV comps).
//   - Remaining = Quantity - Sold - Held; the DB rejects Sold + Held > Quantity.
//   - Inventory only comes back through waitlist.Service.Release.
//
// A seated ticket type (Addendum B) sells named seats: Quantity is the number of seats, and
// Sold and Held are exactly its sold and held seats, because seats change only under the
// same row lock (see seats.go).
type TicketType struct {
	Seq         int64       `json:"-"`
	ID          string      `json:"id"`
	EventID     string      `json:"event_id"`
	OrgID       string      `json:"-"` // the event's org, for scoping and emits
	Name        string      `json:"name"`
	PriceCents  int64       `json:"price_cents"`
	FeeCents    int64       `json:"fee_cents"` // Addendum B: service fee per ticket
	Quantity    int         `json:"quantity"`
	MaxPerOrder int         `json:"max_per_order"`
	SalesStart  *clock.Time `json:"sales_start"`
	SalesEnd    *clock.Time `json:"sales_end"`
	Remaining   int         `json:"remaining"`
	Seated      bool        `json:"seated"`
	Seats       []string    `json:"-"` // the labels to create with a new seated type; never listed (D30)
	Sold        int         `json:"-"`
	Held        int         `json:"-"`
	TaxRateBps  int         `json:"-"` // its event's tax_rate_bps, read with it, for pricing a waitlist promotion
	CreatedAt   clock.Time  `json:"created_at"`
}

// Counter names the inventory counter a change applies to.
type Counter int

const (
	FromHeld Counter = iota // units in pending orders
	FromSold                // units in issued tickets
)

// Opt is one field of a create or PATCH body: Set when the client sent it, Value nil when
// it sent null. PATCH changes only the fields that are Set.
type Opt[T any] struct {
	Set   bool
	Value *T
}

// EventFields are the client-settable event fields (the create body, and any subset of
// them for PATCH). Status, org and ids are never client-settable (T7).
//
// TeamID (Addendum A) keeps absent and null apart: on PATCH, absent leaves the team as it is
// and null moves the event to no team; on create both mean no team. Who may set or change
// it is CheckCreateTeam and CheckMove, checked before Apply.
type EventFields struct {
	Title         Opt[string] `json:"title"`
	Description   Opt[string] `json:"description"`
	Timezone      Opt[string] `json:"timezone"`
	StartsAtLocal Opt[string] `json:"starts_at_local"`
	EndsAtLocal   Opt[string] `json:"ends_at_local"`
	TeamID        Opt[string] `json:"team_id"`
	TaxRateBps    Opt[int]    `json:"tax_rate_bps"`
}

// TicketTypeFields are the client-settable ticket type fields.
type TicketTypeFields struct {
	Name        Opt[string]   `json:"name"`
	PriceCents  Opt[int64]    `json:"price_cents"`
	FeeCents    Opt[int64]    `json:"fee_cents"`
	Quantity    Opt[int]      `json:"quantity"`
	MaxPerOrder Opt[int]      `json:"max_per_order"`
	SalesStart  Opt[string]   `json:"sales_start"`
	SalesEnd    Opt[string]   `json:"sales_end"`
	Seats       Opt[[]string] `json:"seats"` // create only: a seated type (Addendum B)
}

// Limits.
const (
	maxTitle       = 200
	maxDescription = 10000
	maxName        = 200
	minPrice       = 0
	maxPrice       = 100_000_000
	maxFee         = 100_000_000 // Addendum B: fee_cents 0 to 100,000,000
	maxTaxRateBps  = 2_500       // Addendum B: tax_rate_bps 0 to 2,500
	minQuantity    = 1
	maxQuantity    = 1_000_000
	minPerOrder    = 1
	maxPerOrder    = 1_000
	defPerOrder    = 10
)

// NewEvent builds a draft event from a create body. Description is optional; tax_rate_bps
// defaults to 0 (null is 400).
func NewEvent(id, orgID string, f EventFields) (Event, error) {
	if err := required(f.Title, "title"); err != nil {
		return Event{}, err
	}
	if err := required(f.Timezone, "timezone"); err != nil {
		return Event{}, err
	}
	if err := required(f.StartsAtLocal, "starts_at_local"); err != nil {
		return Event{}, err
	}
	if err := required(f.EndsAtLocal, "ends_at_local"); err != nil {
		return Event{}, err
	}
	if f.Description.Value == nil {
		f.Description = Opt[string]{}
	}
	return Event{ID: id, OrgID: orgID, Status: Draft}.Apply(f)
}

// Apply returns e with the sent fields changed and validated. When the timezone or a
// local time changes, both UTC instants are recomputed. It does not look at the status:
// call CheckNotCancelled after it (400 comes before 409). A sent team_id (null included)
// replaces the team; the caller has already checked it with CheckCreateTeam or CheckMove.
func (e Event) Apply(f EventFields) (Event, error) {
	if f.TeamID.Set {
		e.TeamID = f.TeamID.Value
	}
	for _, s := range []struct {
		dst  *string
		o    Opt[string]
		name string
	}{
		{&e.Title, f.Title, "title"}, {&e.Description, f.Description, "description"},
		{&e.Timezone, f.Timezone, "timezone"}, {&e.StartsAtLocal, f.StartsAtLocal, "starts_at_local"},
		{&e.EndsAtLocal, f.EndsAtLocal, "ends_at_local"},
	} {
		if err := take(s.dst, s.o, s.name); err != nil {
			return e, err
		}
	}
	if err := take(&e.TaxRateBps, f.TaxRateBps, "tax_rate_bps"); err != nil {
		return e, err
	}
	if e.TaxRateBps < 0 || e.TaxRateBps > maxTaxRateBps {
		return e, apperr.Invalid("tax_rate_bps must be an integer from 0 to %d", maxTaxRateBps)
	}
	if strings.TrimSpace(e.Title) == "" || utf8.RuneCountInString(e.Title) > maxTitle {
		return e, apperr.Invalid("title must be 1 to %d characters", maxTitle)
	}
	if utf8.RuneCountInString(e.Description) > maxDescription {
		return e, apperr.Invalid("description must be at most %d characters", maxDescription)
	}
	if !f.Timezone.Set && !f.StartsAtLocal.Set && !f.EndsAtLocal.Set {
		return e, nil
	}
	loc, err := LoadZone(e.Timezone)
	if err != nil {
		return e, err
	}
	start, err := LocalToUTC(loc, e.StartsAtLocal, "starts_at_local")
	if err != nil {
		return e, err
	}
	end, err := LocalToUTC(loc, e.EndsAtLocal, "ends_at_local")
	if err != nil {
		return e, err
	}
	if !end.After(start) {
		return e, apperr.Invalid("ends_at must be after starts_at")
	}
	e.StartsAt, e.EndsAt = clock.T(start), clock.T(end)
	return e, nil
}

// CheckNotCancelled refuses any change to a cancelled event or its ticket types.
func (e Event) CheckNotCancelled() error {
	if e.Status == Cancelled {
		return apperr.New(apperr.EventCancelled, "event is cancelled")
	}
	return nil
}

// CheckCreateTeam is who may create an event in teamID (nil: no team). Addendum A: "On
// create, staff in teams can set team_id to no team or to any team whose events they would
// cover. Staff in no team can set any team of the org." That is exactly sc.Covers, which
// is also true for owners. Otherwise 403 (D13). teamID is already known to be a team of
// the org (404 first).
func CheckCreateTeam(sc teams.Scope, teamID *string) error {
	if !sc.Covers(teamID) {
		return apperr.ForbiddenErr()
	}
	return nil
}

// TeamChange is the team f gives e, and whether that changes e's team. An absent team_id,
// or the team the event already has, is no change and needs no team permission.
func (e Event) TeamChange(f EventFields) (to *string, changed bool) {
	if !f.TeamID.Set {
		return e.TeamID, false
	}
	to = f.TeamID.Value
	same := (to == nil && e.TeamID == nil) || (to != nil && e.TeamID != nil && *to == *e.TeamID)
	return to, !same
}

// CheckMove is who may change an event's team from `from` to `to` (nil: no team).
// Addendum A: "the org owner role, or leading the event's current team and the new team.
// Leads can't move an event to no team. Anyone else gets 403 if they can see the event."
// sc.Leads(nil) is false for everyone but an owner, so moving to no team, and giving a
// no-team event a team (D14), are owner-only through the same call.
func CheckMove(sc teams.Scope, from, to *string) error {
	if !sc.Leads(from) || !sc.Leads(to) {
		return apperr.ForbiddenErr()
	}
	return nil
}

// Publish returns e published. Publishing a published event changes nothing.
func (e Event) Publish(hasTicketTypes bool) (Event, error) {
	if err := e.CheckNotCancelled(); err != nil {
		return e, err
	}
	if e.Status == Published {
		return e, nil
	}
	if !hasTicketTypes {
		return e, apperr.New(apperr.NoTicketTypes, "an event needs at least one ticket type to be published")
	}
	e.Status = Published
	return e, nil
}

// LoadZone returns the IANA time zone called name, or 400 validation_error.
func LoadZone(name string) (*time.Location, error) {
	bad := apperr.Invalid("timezone must be an IANA time zone name such as America/Toronto")
	// LoadLocation maps "" and "Local" to zones that aren't IANA names.
	if name == "" || name == "Local" || len(name) > 64 {
		return nil, bad
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, bad
	}
	return loc, nil
}

var localRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2})?$`)

// LocalToUTC resolves a wall-clock time (YYYY-MM-DDTHH:MM, optionally :SS, no offset) in
// loc to a UTC instant. A time skipped by a DST jump forward is 400 invalid_local_time; a
// time that occurs twice at a DST fall back resolves to the earlier occurrence.
func LocalToUTC(loc *time.Location, local, field string) (time.Time, error) {
	layout := "2006-01-02T15:04"
	if len(local) == len("2006-01-02T15:04:05") {
		layout = "2006-01-02T15:04:05"
	}
	bad := apperr.Invalid("%s must be a local time like 2027-03-14T10:00", field)
	if !localRe.MatchString(local) {
		return time.Time{}, bad
	}
	wall, err := time.Parse(layout, local) // read as UTC: the wall clock's fields
	if err != nil {
		return time.Time{}, bad
	}
	// Every instant whose wall clock in loc equals wall is wall minus that instant's
	// offset. Try each offset loc uses within a day of wall and keep the earliest match.
	var best time.Time
	found := false
	for h := -26; h <= 26; h++ {
		_, off := wall.Add(time.Duration(h) * time.Hour).In(loc).Zone()
		t := wall.Add(-time.Duration(off) * time.Second)
		if sameWall(t.In(loc), wall) && (!found || t.Before(best)) {
			best, found = t, true
		}
	}
	if !found {
		return time.Time{}, apperr.New(apperr.InvalidLocalTime, "%s %s does not exist in %s (DST jump forward)", field, local, loc)
	}
	return best.UTC(), nil
}

func sameWall(t, wall time.Time) bool {
	y, mo, d := t.Date()
	h, mi, s := t.Clock()
	wy, wmo, wd := wall.Date()
	wh, wmi, ws := wall.Clock()
	return y == wy && mo == wmo && d == wd && h == wh && mi == wmi && s == ws
}

// NewTicketType builds a ticket type from a create body: name and price_cents are required,
// and exactly one of quantity or seats (Addendum B: "Sending both seats and quantity, or
// neither, returns 400"; null counts as not sent). A seated type's quantity is its number of
// seats. max_per_order defaults to 10; fee_cents defaults to 0 (null is 400); the sales
// bounds are optional.
func NewTicketType(id, eventID string, f TicketTypeFields) (TicketType, error) {
	if err := required(f.Name, "name"); err != nil {
		return TicketType{}, err
	}
	if err := required(f.PriceCents, "price_cents"); err != nil {
		return TicketType{}, err
	}
	seats := f.Seats.Value
	f.Seats = Opt[[]string]{} // Apply refuses seats: they are set here, once
	switch {
	case seats != nil && f.Quantity.Value != nil:
		return TicketType{}, apperr.Invalid("send either quantity or seats, not both")
	case seats != nil:
		if err := CheckSeatLabels(*seats); err != nil {
			return TicketType{}, err
		}
		n := len(*seats)
		f.Quantity = Opt[int]{Set: true, Value: &n}
	default:
		if err := required(f.Quantity, "quantity (or seats)"); err != nil {
			return TicketType{}, err
		}
	}
	if f.MaxPerOrder.Value == nil {
		f.MaxPerOrder = Opt[int]{}
	}
	t, err := TicketType{ID: id, EventID: eventID, MaxPerOrder: defPerOrder}.Apply(f)
	if err == nil && seats != nil {
		t.Seated, t.Seats = true, *seats
	}
	return t, err
}

// Apply returns t with the sent fields changed and validated. A null sales bound clears
// it. It does not check sold and held: call CheckQuantity under the row lock. Seats never
// change after create, and a seated type's quantity is its seats: PATCH with seats (any
// type) or quantity (a seated type) is 400.
func (t TicketType) Apply(f TicketTypeFields) (TicketType, error) {
	if f.Seats.Set {
		return t, apperr.Invalid("seats can't be changed after the ticket type is created")
	}
	if t.Seated && f.Quantity.Set {
		return t, apperr.Invalid("the quantity of a seated ticket type is its number of seats and can't be changed")
	}
	if err := take(&t.Name, f.Name, "name"); err != nil {
		return t, err
	}
	if err := take(&t.PriceCents, f.PriceCents, "price_cents"); err != nil {
		return t, err
	}
	if err := take(&t.FeeCents, f.FeeCents, "fee_cents"); err != nil {
		return t, err
	}
	if err := take(&t.Quantity, f.Quantity, "quantity"); err != nil {
		return t, err
	}
	if err := take(&t.MaxPerOrder, f.MaxPerOrder, "max_per_order"); err != nil {
		return t, err
	}
	var err error
	if t.SalesStart, err = takeUTC(t.SalesStart, f.SalesStart, "sales_start"); err != nil {
		return t, err
	}
	if t.SalesEnd, err = takeUTC(t.SalesEnd, f.SalesEnd, "sales_end"); err != nil {
		return t, err
	}
	switch {
	case strings.TrimSpace(t.Name) == "" || utf8.RuneCountInString(t.Name) > maxName:
		return t, apperr.Invalid("name must be 1 to %d characters", maxName)
	case t.PriceCents < minPrice || t.PriceCents > maxPrice:
		return t, apperr.Invalid("price_cents must be an integer from %d to %d", minPrice, maxPrice)
	case t.FeeCents < 0 || t.FeeCents > maxFee:
		return t, apperr.Invalid("fee_cents must be an integer from 0 to %d", maxFee)
	case t.Quantity < minQuantity || t.Quantity > maxQuantity:
		return t, apperr.Invalid("quantity must be an integer from %d to %d", minQuantity, maxQuantity)
	case t.MaxPerOrder < minPerOrder || t.MaxPerOrder > maxPerOrder:
		return t, apperr.Invalid("max_per_order must be an integer from %d to %d", minPerOrder, maxPerOrder)
	case t.SalesStart != nil && t.SalesEnd != nil && !t.SalesEnd.After(t.SalesStart.Time):
		return t, apperr.Invalid("sales_end must be after sales_start")
	}
	t.Remaining = t.Quantity - t.Sold - t.Held
	return t, nil
}

// CheckQuantity refuses a quantity below what is already sold or held.
func (t TicketType) CheckQuantity() error {
	if t.Quantity < t.Sold+t.Held {
		return apperr.New(apperr.QuantityBelowSold, "quantity cannot go below the %d tickets sold or held", t.Sold+t.Held)
	}
	return nil
}

func required[T any](o Opt[T], name string) error {
	if o.Value == nil {
		return apperr.Invalid("%s is required", name)
	}
	return nil
}

// take copies a sent, non-null value into dst. null is refused for these fields.
func take[T any](dst *T, o Opt[T], name string) error {
	if !o.Set {
		return nil
	}
	if o.Value == nil {
		return apperr.Invalid("%s must not be null", name)
	}
	*dst = *o.Value
	return nil
}

// takeUTC applies a sent sales bound: an RFC 3339 timestamp, or null to clear it.
func takeUTC(cur *clock.Time, o Opt[string], name string) (*clock.Time, error) {
	if !o.Set {
		return cur, nil
	}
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
