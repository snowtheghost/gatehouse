package checkin

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
	"github.com/snowtheghost/gatehouse/internal/webhooks"
)

type Service struct {
	pool     *pgxpool.Pool
	store    Store
	events   *events.Service
	webhooks *webhooks.Service
}

func NewService(pool *pgxpool.Pool, store Store, ev *events.Service, wh *webhooks.Service) *Service {
	return &Service{pool: pool, store: store, events: ev, webhooks: wh}
}

// Event is the load step for {eventId}: events.EventForCaller, 404 unless the event is
// orgID's and the caller covers it (Addendum A rule 8).
func (s *Service) Event(ctx context.Context, orgID, userID string, role httpx.Role, eventID string) (events.Event, error) {
	return s.events.EventForCaller(ctx, orgID, userID, role, eventID)
}

// CheckIn checks in the ticket with code for eventID of orgID, exactly once, and fires
// ticket.checked_in in the same transaction. A miss is 404 (no such ticket in this event),
// 409 ticket_void or 409 already_checked_in.
func (s *Service) CheckIn(ctx context.Context, orgID, eventID, code string) (Ticket, error) {
	if err := ValidateCode(code); err != nil {
		return Ticket{}, err
	}
	var t Ticket
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		t, err = s.store.CheckIn(ctx, tx, orgID, eventID, code)
		if errors.Is(err, errNoRows) {
			status, err := s.store.StatusByCode(ctx, tx, orgID, eventID, code)
			if err != nil && !errors.Is(err, errNoRows) {
				return err
			}
			return Miss(status, err == nil)
		}
		if err != nil {
			return err
		}
		return s.webhooks.Emit(ctx, tx, orgID, eventID, webhooks.TicketCheckedIn, map[string]any{"ticket": t})
	})
	return t, err
}

// Attendees lists the event's tickets in every status, oldest first; q (if not empty)
// keeps those whose holder name or email contains it, ignoring case.
func (s *Service) Attendees(ctx context.Context, orgID, eventID, q string, after int64, limit int) ([]Ticket, error) {
	pattern := ""
	if q != "" {
		pattern = SearchPattern(q)
	}
	return s.store.Attendees(ctx, s.pool, orgID, eventID, pattern, after, limit)
}
