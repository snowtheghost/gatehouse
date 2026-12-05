package waitlist

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
	"github.com/snowtheghost/gatehouse/internal/webhooks"
)

type Service struct {
	pool     *pgxpool.Pool
	store    Store
	events   *events.Service
	orders   *orders.Service
	webhooks *webhooks.Service
}

func NewService(pool *pgxpool.Pool, store Store, ev *events.Service, ord *orders.Service, wh *webhooks.Service) *Service {
	return &Service{pool: pool, store: store, events: ev, orders: ord, webhooks: wh}
}

// Join puts userID at the back of the waitlist of ticket type ttID of event eventID and
// returns their position: 404 unless the event is published and the ticket type is its,
// then 409 sales_closed, not_sold_out, already_on_waitlist.
func (s *Service) Join(ctx context.Context, userID, eventID, ttID string) (int, error) {
	if !ids.Plausible(eventID) || !ids.Plausible(ttID) {
		return 0, apperr.NotFoundf("ticket type")
	}
	var pos int
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		// The ticket type's row lock serialises joins with each other and with Release, so
		// entries are numbered in commit order and the position given here is exact. The
		// event is read after the lock, so a cancel that committed first is seen.
		locked, err := s.events.LockTicketTypes(ctx, tx, eventID, []string{ttID})
		if err != nil {
			return err
		}
		if len(locked) == 0 || locked[0].EventID != eventID {
			return apperr.NotFoundf("ticket type")
		}
		tt := locked[0]
		e, err := s.events.EventInOrg(ctx, tx, tt.OrgID, eventID)
		if err != nil {
			return err
		}
		if err := CheckJoin(e, tt, clock.Now()); err != nil {
			return err
		}
		joined, err := s.store.Insert(ctx, tx, tt.ID, userID)
		if err != nil {
			return err
		}
		if !joined {
			return apperr.New(apperr.AlreadyOnWaitlist, "you are already on this waitlist")
		}
		pos, _, err = s.store.Position(ctx, tx, eventID, tt.ID, userID)
		return err
	})
	return pos, err
}

// Position returns userID's place on the waitlist, or 404 when they are not on it.
func (s *Service) Position(ctx context.Context, userID, eventID, ttID string) (int, error) {
	if !ids.Plausible(eventID) || !ids.Plausible(ttID) {
		return 0, apperr.NotFoundf("waitlist entry")
	}
	pos, ok, err := s.store.Position(ctx, s.pool, eventID, ttID, userID)
	if err == nil && !ok {
		return 0, apperr.NotFoundf("waitlist entry")
	}
	return pos, err
}

// Leave takes userID off the waitlist, or 404 when they are not on it. Everyone behind
// them moves up, since positions are counted, not stored.
func (s *Service) Leave(ctx context.Context, userID, eventID, ttID string) error {
	if !ids.Plausible(eventID) || !ids.Plausible(ttID) {
		return apperr.NotFoundf("waitlist entry")
	}
	ok, err := s.store.Delete(ctx, s.pool, eventID, ttID, userID)
	if err == nil && !ok {
		return apperr.NotFoundf("waitlist entry")
	}
	return err
}

// Release returns units of ticket type tt to sale. It is the ONLY way inventory comes back
// (order cancel, order expiry, refund, event cancel). Call it inside tx while holding tt's
// row lock (events.Service.LockTicketTypes); pass the tt returned by that lock.
//
// from names where the units come out of:
//   - events.FromHeld: a pending order was cancelled or expired (its units were in held);
//   - events.FromSold: tickets were voided by a refund or event cancel (units were in sold).
//
// For each unit, in order:
//   - If the waitlist has someone (and the event isn't cancelled), the oldest entry is removed
//     and gets a 1-unit order (orders.CreatePromotedOrder), priced like any order and paid
//     at once only when its total is 0 (D29); waitlist.promoted fires with {"order": ...}.
//     The unit moves to that order instead of going back on sale:
//     order pending (total > 0): from held: no change;      from sold: sold -1, held +1.
//     order paid (total 0):      from held: held -1, sold +1; from sold: no change.
//     A free promoted order also fires order.paid with {"order", "tickets"} (like any order
//     that becomes paid).
//   - Otherwise the unit goes back on public sale: from held: held -1; from sold: sold -1.
//
// Event cancel clears the waitlist before releasing; Release also never promotes for a
// cancelled event. It returns the promoted orders.
func (s *Service) Release(ctx context.Context, tx db.Q, tt events.TicketType, units int, from events.Counter) ([]orders.Order, error) {
	status, err := s.store.EventStatus(ctx, tx, tt.ID)
	if err != nil {
		return nil, err
	}
	var promoted []orders.Order
	dSold, dHeld := 0, 0
	for i := 0; i < units; i++ {
		userID, ok := "", false
		if status != events.Cancelled {
			if userID, ok, err = s.store.PopFirst(ctx, tx, tt.ID); err != nil {
				return nil, err
			}
		}
		if !ok {
			if from == events.FromHeld {
				dHeld--
			} else {
				dSold--
			}
			continue
		}
		o, tickets, err := s.orders.CreatePromotedOrder(ctx, tx, tt, userID)
		if err != nil {
			return nil, fmt.Errorf("promote from waitlist: %w", err)
		}
		switch {
		case o.Status == orders.Pending && from == events.FromSold:
			dSold, dHeld = dSold-1, dHeld+1
		case o.Status == orders.Paid && from == events.FromHeld:
			dSold, dHeld = dSold+1, dHeld-1
		}
		if err := s.webhooks.Emit(ctx, tx, tt.OrgID, tt.EventID, webhooks.WaitlistPromoted, map[string]any{"order": o}); err != nil {
			return nil, err
		}
		if o.Status == orders.Paid {
			if err := s.webhooks.Emit(ctx, tx, tt.OrgID, tt.EventID, webhooks.OrderPaid, map[string]any{"order": o, "tickets": tickets}); err != nil {
				return nil, err
			}
		}
		promoted = append(promoted, o)
	}
	if dSold == 0 && dHeld == 0 {
		return promoted, nil
	}
	return promoted, s.events.AddCounters(ctx, tx, tt.ID, dSold, dHeld)
}

// ReleaseUnits is Release for event cancel (piece 8), which can't name orders.Order (orders
// imports events): it drops the promoted orders, and a cancelled event never has any.
func (s *Service) ReleaseUnits(ctx context.Context, tx db.Q, tt events.TicketType, units int, from events.Counter) error {
	_, err := s.Release(ctx, tx, tt, units, from)
	return err
}
