package events

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

type Service struct {
	pool  *pgxpool.Pool
	store Store
}

func NewService(pool *pgxpool.Pool, store Store) *Service { return &Service{pool: pool, store: store} }

// EventInOrg is the scoped loader for an event under /orgs/{orgId}: the event if it
// belongs to orgID (any status), else 404. The org check is in the SQL (T2).
func (s *Service) EventInOrg(ctx context.Context, q db.Q, orgID, eventID string) (Event, error) {
	if !ids.Plausible(eventID) {
		return Event{}, apperr.NotFoundf("event")
	}
	e, err := s.store.EventInOrg(ctx, q, orgID, eventID)
	if errors.Is(err, errNoRows) {
		return e, apperr.NotFoundf("event")
	}
	return e, err
}

// TicketTypeInEvent is the scoped loader for a ticket type: the ticket type if it belongs
// to eventID, else 404. Load the event first through EventInOrg (or a public loader).
func (s *Service) TicketTypeInEvent(ctx context.Context, q db.Q, eventID, ttID string) (TicketType, error) {
	if !ids.Plausible(ttID) {
		return TicketType{}, apperr.NotFoundf("ticket type")
	}
	t, err := s.store.TicketTypeInEvent(ctx, q, eventID, ttID)
	if errors.Is(err, errNoRows) {
		return t, apperr.NotFoundf("ticket type")
	}
	return t, err
}

// LockTicketTypes locks the given ticket types (SELECT ... FOR UPDATE) inside tx, always in
// ascending id order so concurrent orders never deadlock, and returns them in that order
// with fresh counters. Duplicates are ignored; ids that don't exist are simply absent from
// the result (the caller decides: e.g. orders answer 400 for a ticket type not in the event).
// Every change to sold/held must happen while holding these locks (T20).
func (s *Service) LockTicketTypes(ctx context.Context, tx db.Q, ttIDs []string) ([]TicketType, error) {
	sorted := slices.Clone(ttIDs)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	return s.store.LockTicketTypes(ctx, tx, sorted)
}

// AddCounters changes a locked ticket type's counters by dSold and dHeld (may be negative).
// The DB rejects negative counters and sold + held > quantity.
func (s *Service) AddCounters(ctx context.Context, tx db.Q, ttID string, dSold, dHeld int) error {
	return s.store.AddCounters(ctx, tx, ttID, dSold, dHeld)
}
