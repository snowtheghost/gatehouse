package waitlist

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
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
//     and gets a 1-unit order (orders.CreatePromotedOrder); waitlist.promoted fires with
//     {"order": ...}. The unit moves to that order instead of going back on sale:
//     price > 0, order pending: from held: no change;      from sold: sold -1, held +1.
//     price = 0, order paid:    from held: held -1, sold +1; from sold: no change.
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
		case tt.PriceCents > 0 && from == events.FromSold:
			dSold, dHeld = dSold-1, dHeld+1
		case tt.PriceCents == 0 && from == events.FromHeld:
			dSold, dHeld = dSold+1, dHeld-1
		}
		if err := s.webhooks.Emit(ctx, tx, tt.OrgID, webhooks.WaitlistPromoted, map[string]any{"order": o}); err != nil {
			return nil, err
		}
		if o.Status == orders.Paid {
			if err := s.webhooks.Emit(ctx, tx, tt.OrgID, webhooks.OrderPaid, map[string]any{"order": o, "tickets": tickets}); err != nil {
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
