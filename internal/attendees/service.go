package attendees

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

type Service struct {
	pool   *pgxpool.Pool
	store  Store
	events *events.Service
}

func NewService(pool *pgxpool.Pool, store Store, ev *events.Service) *Service {
	return &Service{pool: pool, store: store, events: ev}
}

// Event is the load step for {eventId} on the import and export routes:
// events.EventForCaller, 404 unless the event is orgID's and the caller covers it (Addendum A
// rule 8). The export is per event, so this is also what filters it.
func (s *Service) Event(ctx context.Context, orgID, userID string, role httpx.Role, eventID string) (events.Event, error) {
	return s.events.EventForCaller(ctx, orgID, userID, role, eventID)
}

// ImportResult is the body of a successful import.
type ImportResult struct {
	Imported int        `json:"imported"`
	Errors   []RowError `json:"errors"`
}

// Import issues one complimentary ticket per valid row of file, all or nothing: 400/413 for
// a bad file, 409 event_cancelled, 409 sold_out if any ticket type lacks the room. The
// event's ticket types stay locked (ascending id order) from the count to the insert, so
// concurrent imports and orders never oversell (T20).
func (s *Service) Import(ctx context.Context, orgID, eventID string, file []byte) (ImportResult, error) {
	rows, rowErrs, err := ParseImport(file)
	if err != nil {
		return ImportResult{}, err
	}
	var res ImportResult
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		ttIDs, err := s.store.TicketTypeIDs(ctx, tx, orgID, eventID)
		if err != nil {
			return err
		}
		locked, err := s.events.LockTicketTypes(ctx, tx, eventID, ttIDs)
		if err != nil {
			return err
		}
		ev, err := s.events.EventInOrg(ctx, tx, orgID, eventID) // read after the locks: fresh status
		if err != nil {
			return err
		}
		if err := ev.CheckNotCancelled(); err != nil {
			return err
		}
		types := make([]TicketType, len(locked))
		for i, t := range locked {
			types[i] = TicketType{ID: t.ID, Name: t.Name, Remaining: t.Remaining, Seated: t.Seated}
		}
		comps, need, planErrs, err := PlanImport(rows, types)
		if err != nil {
			return err
		}
		for i := range comps {
			comps[i].ID, comps[i].Code = ids.New(ids.Ticket), ids.TicketCode()
		}
		if err := s.store.InsertComps(ctx, tx, orgID, eventID, comps); err != nil {
			return err
		}
		for ttID, n := range need {
			if err := s.events.AddCounters(ctx, tx, ttID, n, 0); err != nil {
				return err
			}
		}
		res = ImportResult{Imported: len(comps), Errors: SortErrors(append(append([]RowError{}, rowErrs...), planErrs...))}
		return nil
	})
	return res, err
}

// Export returns every ticket of the event, in every status, oldest first.
func (s *Service) Export(ctx context.Context, orgID, eventID string) ([]Attendee, error) {
	return s.store.Attendees(ctx, s.pool, orgID, eventID)
}
