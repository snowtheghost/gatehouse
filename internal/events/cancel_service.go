package events

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/webhooks"
)

// Cancels is the event cancel cascade (piece 8). The domains it calls import events, so it
// names them through the two small interfaces below; main wires them.
type Cancels struct {
	pool     *pgxpool.Pool
	store    CancelStore
	events   *Service
	refunds  Refunder
	release  Releaser
	webhooks *webhooks.Service
	promos   PromoReleaser
}

// Refunder is payments.Refunds (piece 6).
type Refunder interface {
	// RefundAllTickets refunds, inside tx, every ticket not yet void of orgID's order if it
	// is paid or partially_refunded (one refund ledger entry, tickets void, units released,
	// order refunded, order.refunded); for any other order it does nothing.
	RefundAllTickets(ctx context.Context, tx db.Q, orgID, orderID string) error
}

// Releaser is waitlist.Service: the only way inventory comes back.
type Releaser interface {
	ReleaseUnits(ctx context.Context, tx db.Q, tt TicketType, units int, from Counter) error
}

// PromoReleaser is promos.Service (Addendum B): it releases the promo code redemptions of
// the event's pending orders, which the cancel cancels before they are paid.
type PromoReleaser interface {
	// ReleasePending locks the event's promo codes (after the ticket types) and deletes the
	// redemptions of its orders still pending, inside tx.
	ReleasePending(ctx context.Context, tx db.Q, orgID, eventID string) error
}

// WithPromos gives the cancel the promo codes. main calls it once, after NewCancels.
func (s *Cancels) WithPromos(p PromoReleaser) *Cancels {
	s.promos = p
	return s
}

func NewCancels(pool *pgxpool.Pool, store CancelStore, ev *Service, refunds Refunder, release Releaser, wh *webhooks.Service) *Cancels {
	return &Cancels{pool: pool, store: store, events: ev, refunds: refunds, release: release, webhooks: wh}
}

// errOrdersChanged: an order of the event appeared after its orders were locked.
var errOrdersChanged = errors.New("an order of the event appeared during the cancel")

// cancelAttempts bounds the retries for errOrdersChanged (each needs a waitlist promotion
// committing at the same moment).
const cancelAttempts = 3

// Cancel is POST /api/orgs/{orgId}/events/{eventId}/cancel (the route checks owner only).
// It retries the whole transaction when an order appeared while it ran (see cancel).
func (s *Cancels) Cancel(ctx context.Context, orgID, eventID string) (Event, error) {
	for attempt := 1; ; attempt++ {
		e, err := s.cancel(ctx, orgID, eventID)
		if !errors.Is(err, errOrdersChanged) || attempt == cancelAttempts {
			return e, err
		}
	}
}

// cancel runs the cascade in ONE transaction, taking locks in the order every other
// writer takes them, so none deadlock:
//
//  1. the event row FOR NO KEY UPDATE (404 unless orgID's), then 409 event_cancelled if it
//     already is. Orders being created hold it FOR SHARE: they finish first, or wait and
//     then see the event cancelled (404);
//  2. every order of the event FOR UPDATE, in every status. A pay holds its order row
//     before the ticket types, so a pay in flight finishes first and leaves a paid order
//     (refunded in step 5), or waits and then finds it no longer pending (409);
//  3. EVERY ticket type of the event, through the platform lock (ascending id), before any
//     refund: a CSV import locks the ticket types it names in that same order without the
//     event row, so locking them one order at a time inside the refunds would deadlock
//     against it. From here no order can appear: creating one waits on the event row, a
//     waitlist promotion on the ticket types. One that appeared after step 2 (a promotion
//     committed by a buyer's cancel, an expiry or a refund that held one of the orders step
//     2 waited for) was not locked there: start again (errOrdersChanged);
//  4. status cancelled, before anything is released, so Release never promotes anyone
//     from the waitlist: the event is dead;
//  5. every order through piece 6's RefundAllTickets: paid and partially refunded orders
//     are refunded for every ticket not yet void, checked-in ones included, with a refund
//     ledger entry and order.refunded each; other orders are left alone. Its own ticket type
//     lock re-locks rows this transaction already holds, so it never waits. It locks the
//     order's tickets after the ticket types, which is safe: nothing holds a ticket row and
//     then waits for a ticket type or an order (check-in locks only the ticket; pays and
//     refunds queue on the order rows held since step 2; imports insert new tickets);
//  6. void every ticket still not void (comp tickets from CSV import: no order, no payment,
//     never refunded) and release their units;
//  7. cancel every pending order (status cancelled) and release the units they held; their
//     promo code redemptions are released first (Addendum B: an order cancelled before it
//     is paid releases its redemption), under the promo row locks, taken after the ticket
//     types like everywhere else; then free every seat still taken (Addendum B: step 5
//     freed the refunded ones);
//  8. clear the waitlist;
//  9. event.cancelled, last.
func (s *Cancels) cancel(ctx context.Context, orgID, eventID string) (Event, error) {
	var out Event
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		e, err := s.events.lockEvent(ctx, tx, orgID, eventID)
		if err != nil {
			return err
		}
		next, err := e.Cancel()
		if err != nil {
			return err
		}
		orderIDs, err := s.store.LockOrders(ctx, tx, orgID, eventID)
		if err != nil {
			return err
		}
		tts, err := s.lockTicketTypes(ctx, tx, eventID)
		if err != nil {
			return err
		}
		n, err := s.store.CountOrders(ctx, tx, orgID, eventID)
		if err != nil {
			return err
		}
		if n != len(orderIDs) {
			return errOrdersChanged
		}
		if out, err = s.events.store.UpdateEvent(ctx, tx, orgID, next); err != nil {
			return err
		}
		for _, id := range orderIDs {
			if err := s.refunds.RefundAllTickets(ctx, tx, orgID, id); err != nil {
				return err
			}
		}
		sold, err := s.store.VoidTickets(ctx, tx, orgID, eventID)
		if err != nil {
			return err
		}
		if err := s.releaseUnits(ctx, tx, tts, sold, FromSold); err != nil {
			return err
		}
		if err := s.promos.ReleasePending(ctx, tx, orgID, eventID); err != nil {
			return err
		}
		held, err := s.store.CancelPendingOrders(ctx, tx, orgID, eventID)
		if err != nil {
			return err
		}
		if err := s.releaseUnits(ctx, tx, tts, held, FromHeld); err != nil {
			return err
		}
		if err := s.store.FreeSeats(ctx, tx, orgID, eventID); err != nil {
			return err
		}
		if err := s.store.ClearWaitlist(ctx, tx, orgID, eventID); err != nil {
			return err
		}
		return s.webhooks.Emit(ctx, tx, orgID, eventID, webhooks.EventCancelled, map[string]any{"event": out})
	})
	return out, err
}

// lockTicketTypes locks every ticket type of eventID (already scoped to its org by the event
// lock) through the platform lock, and returns them by id.
func (s *Cancels) lockTicketTypes(ctx context.Context, tx db.Q, eventID string) (map[string]TicketType, error) {
	all, err := s.events.store.TicketTypesOf(ctx, tx, []string{eventID})
	if err != nil {
		return nil, err
	}
	ttIDs := make([]string, len(all))
	for i, t := range all {
		ttIDs[i] = t.ID
	}
	locked, err := s.events.LockTicketTypes(ctx, tx, eventID, ttIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]TicketType, len(locked))
	for _, t := range locked {
		out[t.ID] = t
	}
	return out, nil
}

// releaseUnits gives back units (by ticket type id) through Release; the ticket types are
// locked and the event is cancelled, so nobody is promoted.
func (s *Cancels) releaseUnits(ctx context.Context, tx db.Q, tts map[string]TicketType, units map[string]int, from Counter) error {
	for ttID, n := range units {
		tt, ok := tts[ttID]
		if !ok { // never: tickets and items of the event are of its ticket types
			return fmt.Errorf("cancel: ticket type %s is not locked", ttID)
		}
		if err := s.release.ReleaseUnits(ctx, tx, tt, n, from); err != nil {
			return err
		}
	}
	return nil
}
