package events

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
	"github.com/snowtheghost/gatehouse/internal/teams"
)

type Service struct {
	pool  *pgxpool.Pool
	store Store
	teams *teams.Service
}

func NewService(pool *pgxpool.Pool, store Store) *Service { return &Service{pool: pool, store: store} }

// WithTeams gives the service the team tree (Addendum A): the one shared teams.Scope behind
// EventForCaller, the filtered event list, and team_id on create and PATCH. main wires it.
func (s *Service) WithTeams(t *teams.Service) *Service {
	s.teams = t
	return s
}

// EventForCaller is THE loader for {eventId} on every org route that takes an event or
// something inside it: event detail, PATCH, publish, cancel, ticket types, cover upload,
// check-in, the attendee list, CSV import and export. It answers the event if it is
// orgID's and the caller covers it, else the same 404 as an unknown id (Addendum A rule 8:
// "Events a staff member can't see are 404 for them, not 403"). It runs in the pipeline's
// load step, so this 404 comes before any 403 or 400. Public routes never use it (rule 9).
func (s *Service) EventForCaller(ctx context.Context, orgID, userID string, role httpx.Role, eventID string) (Event, error) {
	sc, err := s.teams.ScopeFor(ctx, s.pool, orgID, userID, role)
	if err != nil {
		return Event{}, err
	}
	return s.EventForScope(ctx, s.pool, sc, orgID, eventID)
}

// EventForScope is EventInOrg seen through sc: an event sc does not cover is not_found,
// exactly like a missing one.
func (s *Service) EventForScope(ctx context.Context, q db.Q, sc teams.Scope, orgID, eventID string) (Event, error) {
	e, err := s.EventInOrg(ctx, q, orgID, eventID)
	if err != nil {
		return e, err
	}
	if !sc.Covers(e.TeamID) {
		return Event{}, apperr.NotFoundf("event") // hidden, not forbidden (rule 8)
	}
	return e, nil
}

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

// TicketType loads a ticket type of an already loaded event for a route (404 otherwise).
func (s *Service) TicketType(ctx context.Context, eventID, ttID string) (TicketType, error) {
	return s.TicketTypeInEvent(ctx, s.pool, eventID, ttID)
}

// Create adds a draft event to orgID for the caller, in the order the spec gives: 404 for a
// team_id that is not a team of orgID, 403 for a team the caller would not cover (D13),
// then 400 for the other fields.
func (s *Service) Create(ctx context.Context, orgID, userID string, role httpx.Role, f EventFields) (Event, error) {
	if err := s.checkTeam(ctx, orgID, f.TeamID.Value); err != nil {
		return Event{}, err
	}
	sc, err := s.teams.ScopeFor(ctx, s.pool, orgID, userID, role)
	if err != nil {
		return Event{}, err
	}
	if err := CheckCreateTeam(sc, f.TeamID.Value); err != nil {
		return Event{}, err
	}
	e, err := NewEvent(ids.New(ids.Event), orgID, f)
	if err != nil {
		return e, err
	}
	e, err = s.store.InsertEvent(ctx, s.pool, e)
	if errors.Is(err, errNoTeam) { // the team was deleted after checkTeam: it is gone, so 404
		return Event{}, apperr.NotFoundf("team")
	}
	return e, err
}

// checkTeam is the 404 for a team_id from a body: nil (no team) passes; anything else must
// be a team of orgID (teams.Service.Team, the scoped team loader). The events team foreign
// key, (team_id, org_id), enforces the same in the database on every write.
func (s *Service) checkTeam(ctx context.Context, orgID string, teamID *string) error {
	if teamID == nil {
		return nil
	}
	_, err := s.teams.Team(ctx, orgID, *teamID)
	return err
}

// OrgEvents lists the orgID events the caller covers, in every status, fetching up to fetch
// rows after seq after. The scope filter is in the SQL (rule 8), so paging stays exact.
func (s *Service) OrgEvents(ctx context.Context, orgID, userID string, role httpx.Role, after int64, fetch int) ([]ListItem, error) {
	sc, err := s.teams.ScopeFor(ctx, s.pool, orgID, userID, role)
	if err != nil {
		return nil, err
	}
	evs, err := s.store.OrgEvents(ctx, s.pool, orgID, sc.All(), sc.CoveredIDs(), after, fetch)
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

// ShareEvent holds orgID's event FOR SHARE inside tx until tx ends and returns it, 404 if
// it is not orgID's. For a use case that decides on the event's team (a lead's refund): no
// change to the event (Patch moving its team, cancel) can commit until tx ends, so the team
// read here is still the event's team when tx commits.
func (s *Service) ShareEvent(ctx context.Context, tx db.Q, orgID, eventID string) (Event, error) {
	e, err := s.store.ShareEvent(ctx, tx, orgID, eventID)
	if errors.Is(err, errNoRows) {
		return e, apperr.NotFoundf("event")
	}
	return e, err
}

// Patch changes the sent fields of an event for the caller, in the spec's order: 404 for a
// team_id that is not a team of orgID, 403 for a team change the caller may not make
// (CheckMove), 400 if the fields are invalid, then 409 if the event is cancelled. The team
// rule is checked against the locked row, with the scope read in the same transaction.
func (s *Service) Patch(ctx context.Context, orgID, userID string, role httpx.Role, eventID string, f EventFields) (Event, error) {
	if f.TeamID.Set {
		if err := s.checkTeam(ctx, orgID, f.TeamID.Value); err != nil {
			return Event{}, err
		}
	}
	var out Event
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		out = Event{} // InTx may run this again (deadlock retry)
		sc, err := s.teams.ScopeFor(ctx, tx, orgID, userID, role)
		if err != nil {
			return err
		}
		e, err := s.lockEvent(ctx, tx, orgID, eventID)
		if err != nil {
			return err
		}
		if !sc.Covers(e.TeamID) { // moved out of the caller's sight since the route loaded it
			return apperr.NotFoundf("event")
		}
		if to, changed := e.TeamChange(f); changed {
			if err := CheckMove(sc, e.TeamID, to); err != nil {
				return err
			}
		}
		next, err := e.Apply(f)
		if err != nil {
			return err
		}
		if err := e.CheckNotCancelled(); err != nil {
			return err
		}
		out, err = s.store.UpdateEvent(ctx, tx, orgID, next)
		if errors.Is(err, errNoTeam) { // the team was deleted after checkTeam: it is gone, so 404
			return apperr.NotFoundf("team")
		}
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

// AddTicketType adds a ticket type to orgID's event, with its seats when it is seated: 400 if
// invalid, 409 if cancelled.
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
		seats := t.Seats
		t, err = s.store.InsertTicketType(ctx, tx, orgID, t)
		if errors.Is(err, errNoRows) {
			return apperr.NotFoundf("event")
		}
		if err != nil || !t.Seated {
			return err
		}
		return s.store.InsertSeats(ctx, tx, t.ID, seats) // one statement for up to 5,000 seats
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
