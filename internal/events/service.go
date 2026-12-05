package events

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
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

// LockTicketTypes locks the given ticket types of eventID (SELECT ... FOR UPDATE) inside tx,
// always in ascending id order so concurrent orders never deadlock, and returns them in that
// order with fresh counters. Duplicates are ignored; ids that don't exist or belong to another
// event are simply absent from the result, filtered in the SQL (the caller decides: e.g.
// orders answer 400 for a ticket type not in the event).
// Every change to sold/held must happen while holding these locks (T2, T20).
func (s *Service) LockTicketTypes(ctx context.Context, tx db.Q, eventID string, ttIDs []string) ([]TicketType, error) {
	sorted := slices.Clone(ttIDs)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	return s.store.LockTicketTypes(ctx, tx, eventID, sorted)
}

// AddCounters changes a locked ticket type's counters by dSold and dHeld (may be negative).
// The DB rejects negative counters and sold + held > quantity.
func (s *Service) AddCounters(ctx context.Context, tx db.Q, ttID string, dSold, dHeld int) error {
	return s.store.AddCounters(ctx, tx, ttID, dSold, dHeld)
}

// Detail is an event with its ticket types (oldest first).
type Detail struct {
	Event       Event        `json:"event"`
	TicketTypes []TicketType `json:"ticket_types"`
}

// ListItem is an event in a list, with its ticket types.
type ListItem struct {
	Event
	TicketTypes []TicketType `json:"ticket_types"`
}

// Event loads an event of orgID for a route (404 otherwise).
func (s *Service) Event(ctx context.Context, orgID, eventID string) (Event, error) {
	return s.EventInOrg(ctx, s.pool, orgID, eventID)
}

// TicketType loads a ticket type of an already loaded event for a route (404 otherwise).
func (s *Service) TicketType(ctx context.Context, eventID, ttID string) (TicketType, error) {
	return s.TicketTypeInEvent(ctx, s.pool, eventID, ttID)
}

// Create adds a draft event to orgID.
func (s *Service) Create(ctx context.Context, orgID string, f EventFields) (Event, error) {
	e, err := NewEvent(ids.New(ids.Event), orgID, f)
	if err != nil {
		return e, err
	}
	return s.store.InsertEvent(ctx, s.pool, e)
}

// OrgEvents lists orgID's events in every status, fetching up to fetch rows after seq after.
func (s *Service) OrgEvents(ctx context.Context, orgID string, after int64, fetch int) ([]ListItem, error) {
	evs, err := s.store.OrgEvents(ctx, s.pool, orgID, after, fetch)
	if err != nil {
		return nil, err
	}
	return s.withTicketTypes(ctx, evs)
}

// PublishedEvents lists published events (of the org with orgSlug when it is not nil).
// An unknown slug gives an empty list.
func (s *Service) PublishedEvents(ctx context.Context, orgSlug *string, after int64, fetch int) ([]ListItem, error) {
	evs, err := s.store.PublishedEvents(ctx, s.pool, orgSlug, after, fetch)
	if err != nil {
		return nil, err
	}
	return s.withTicketTypes(ctx, evs)
}

// withTicketTypes attaches ticket types to a page of events in one query (no N+1).
func (s *Service) withTicketTypes(ctx context.Context, evs []Event) ([]ListItem, error) {
	out := make([]ListItem, len(evs))
	if len(evs) == 0 {
		return out, nil
	}
	idx := make(map[string]int, len(evs))
	evIDs := make([]string, len(evs))
	for i, e := range evs {
		out[i] = ListItem{Event: e, TicketTypes: []TicketType{}}
		idx[e.ID] = i
		evIDs[i] = e.ID
	}
	tts, err := s.store.TicketTypesOf(ctx, s.pool, evIDs)
	if err != nil {
		return nil, err
	}
	for _, t := range tts {
		i := idx[t.EventID]
		out[i].TicketTypes = append(out[i].TicketTypes, t)
	}
	return out, nil
}

// Detail returns a loaded event with its ticket types.
func (s *Service) Detail(ctx context.Context, e Event) (Detail, error) {
	items, err := s.withTicketTypes(ctx, []Event{e})
	if err != nil {
		return Detail{}, err
	}
	return Detail{Event: e, TicketTypes: items[0].TicketTypes}, nil
}

// PublishedDetail is the public view of an event: 404 unless it is published.
func (s *Service) PublishedDetail(ctx context.Context, eventID string) (Detail, error) {
	if !ids.Plausible(eventID) {
		return Detail{}, apperr.NotFoundf("event")
	}
	e, err := s.store.PublishedEvent(ctx, s.pool, eventID)
	if errors.Is(err, errNoRows) {
		return Detail{}, apperr.NotFoundf("event")
	}
	if err != nil {
		return Detail{}, err
	}
	return s.Detail(ctx, e)
}

// lockEvent locks orgID's event for a change (404 if it isn't there).
func (s *Service) lockEvent(ctx context.Context, tx db.Q, orgID, eventID string) (Event, error) {
	e, err := s.store.LockEvent(ctx, tx, orgID, eventID)
	if errors.Is(err, errNoRows) {
		return e, apperr.NotFoundf("event")
	}
	return e, err
}

// Patch changes the sent fields of an event: 400 if they are invalid, then 409 if the
// event is cancelled.
func (s *Service) Patch(ctx context.Context, orgID, eventID string, f EventFields) (Event, error) {
	var out Event
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		e, err := s.lockEvent(ctx, tx, orgID, eventID)
		if err != nil {
			return err
		}
		next, err := e.Apply(f)
		if err != nil {
			return err
		}
		if err := e.CheckNotCancelled(); err != nil {
			return err
		}
		out, err = s.store.UpdateEvent(ctx, tx, orgID, next)
		return err
	})
	return out, err
}

// Publish publishes a draft that has a ticket type; publishing again changes nothing.
func (s *Service) Publish(ctx context.Context, orgID, eventID string) (Event, error) {
	var out Event
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		e, err := s.lockEvent(ctx, tx, orgID, eventID)
		if err != nil {
			return err
		}
		has, err := s.store.HasTicketTypes(ctx, tx, eventID)
		if err != nil {
			return err
		}
		if out, err = e.Publish(has); err != nil || out.Status == e.Status {
			return err
		}
		out, err = s.store.UpdateEvent(ctx, tx, orgID, out)
		return err
	})
	return out, err
}

// AddTicketType adds a ticket type to orgID's event: 400 if invalid, 409 if cancelled.
func (s *Service) AddTicketType(ctx context.Context, orgID, eventID string, f TicketTypeFields) (TicketType, error) {
	t, err := NewTicketType(ids.New(ids.TicketTyp), eventID, f)
	if err != nil {
		return t, err
	}
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		e, err := s.lockEvent(ctx, tx, orgID, eventID)
		if err != nil {
			return err
		}
		if err := e.CheckNotCancelled(); err != nil {
			return err
		}
		t, err = s.store.InsertTicketType(ctx, tx, orgID, t)
		if errors.Is(err, errNoRows) {
			return apperr.NotFoundf("event")
		}
		return err
	})
	return t, err
}

// PatchTicketType changes the sent fields of a ticket type under its row lock: 400 if
// invalid, then 409 event_cancelled, then 409 quantity_below_sold.
func (s *Service) PatchTicketType(ctx context.Context, orgID, eventID, ttID string, f TicketTypeFields) (TicketType, error) {
	var out TicketType
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		e, err := s.lockEvent(ctx, tx, orgID, eventID)
		if err != nil {
			return err
		}
		locked, err := s.LockTicketTypes(ctx, tx, e.ID, []string{ttID})
		if err != nil {
			return err
		}
		if len(locked) == 0 || locked[0].EventID != e.ID {
			return apperr.NotFoundf("ticket type")
		}
		next, err := locked[0].Apply(f)
		if err != nil {
			return err
		}
		if err := e.CheckNotCancelled(); err != nil {
			return err
		}
		if err := next.CheckQuantity(); err != nil {
			return err
		}
		out, err = s.store.UpdateTicketType(ctx, tx, orgID, next)
		return err
	})
	return out, err
}
