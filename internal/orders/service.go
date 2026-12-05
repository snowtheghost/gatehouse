package orders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
	"github.com/snowtheghost/gatehouse/internal/platform/idem"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
	"github.com/snowtheghost/gatehouse/internal/promos"
	"github.com/snowtheghost/gatehouse/internal/teams"
	"github.com/snowtheghost/gatehouse/internal/webhooks"
)

type Service struct {
	pool     *pgxpool.Pool
	store    Store
	hold     time.Duration // ORDER_HOLD_SECONDS
	events   *events.Service
	webhooks *webhooks.Service
	releaser Releaser
	teams    *teams.Service
	promos   *promos.Service
}

// Releaser gives inventory back to sale, waitlist first: waitlist.Service.Release, the only
// way inventory comes back. (An interface because waitlist imports orders.)
type Releaser interface {
	Release(ctx context.Context, tx db.Q, tt events.TicketType, units int, from events.Counter) ([]Order, error)
}

func NewService(pool *pgxpool.Pool, store Store, hold time.Duration) *Service {
	return &Service{pool: pool, store: store, hold: hold}
}

// WithPromos gives order create and release the promo codes (Addendum B, piece B2). main
// calls it once, with Wire.
func (s *Service) WithPromos(p *promos.Service) *Service {
	s.promos = p
	return s
}

// Wire gives the order use cases the other domains they call. main calls it once, after
// NewService, because the waitlist service needs this service before it exists.
func (s *Service) Wire(ev *events.Service, wh *webhooks.Service, rel Releaser, tm *teams.Service) {
	s.events, s.webhooks, s.releaser, s.teams = ev, wh, rel, tm
}

func (s *Service) withItems(ctx context.Context, q db.Q, o Order, err error) (Order, error) {
	if errors.Is(err, errNoRows) {
		return o, apperr.NotFoundf("order")
	}
	if err != nil {
		return o, err
	}
	o.Items, err = s.store.Items(ctx, q, o.ID)
	return o, err
}

// OrderInOrg is the scoped loader for /orgs/{orgId}/orders/{orderId}: the order if its
// event belongs to orgID, else 404 (T2).
func (s *Service) OrderInOrg(ctx context.Context, q db.Q, orgID, orderID string) (Order, error) {
	if !ids.Plausible(orderID) {
		return Order{}, apperr.NotFoundf("order")
	}
	o, err := s.store.OrderInOrg(ctx, q, orgID, orderID)
	return s.withItems(ctx, q, o, err)
}

// OrderVisibleTo is the scoped loader for /orders/{orderId}: the order if userID is its
// buyer, or an owner/staff of the event's org who covers the event (Addendum A, rule 8),
// else 404. The buyer's own access never depends on teams (rule 9). Pay and cancel then
// answer 403 when !access.Buyer (a member who isn't the buyer).
func (s *Service) OrderVisibleTo(ctx context.Context, q db.Q, userID, orderID string) (Order, Access, error) {
	if !ids.Plausible(orderID) {
		return Order{}, Access{}, apperr.NotFoundf("order")
	}
	o, a, err := s.store.OrderVisibleTo(ctx, q, userID, orderID)
	if err == nil && !a.Buyer {
		sc, serr := s.teams.ScopeFor(ctx, q, o.OrgID, userID, httpx.Role(a.Role))
		if serr != nil {
			return Order{}, Access{}, serr
		}
		if !sc.Covers(a.TeamID) {
			return Order{}, Access{}, apperr.NotFoundf("order")
		}
	}
	o, err = s.withItems(ctx, q, o, err)
	return o, a, err
}

// TicketInOrder is the scoped loader for a ticket of an already-scoped order, else 404.
// (Refunds answer 400 for a ticket from another order: map the 404 there.)
func (s *Service) TicketInOrder(ctx context.Context, q db.Q, orderID, ticketID string) (Ticket, error) {
	if !ids.Plausible(ticketID) {
		return Ticket{}, apperr.NotFoundf("ticket")
	}
	t, err := s.store.TicketInOrder(ctx, q, orderID, ticketID)
	if errors.Is(err, errNoRows) {
		return t, apperr.NotFoundf("ticket")
	}
	return t, err
}

// CreatePromotedOrder creates the 1-unit order for a user promoted from tt's waitlist,
// inside tx, priced like any order (fee and tax, never a promo code: D29). Total > 0:
// pending, held until now + ORDER_HOLD_SECONDS. Total 0: paid with its ticket issued, no
// ledger entry. It does NOT touch counters: Release does that, from the order's status. For
// a seated type the order is for the seat being released ("A freed seat goes to the first
// person in line, as a pending order for that seat"): the caller freed it just before, under
// tt's lock, and TakeFreeSeat gives it to this order, held or sold; the item names it (D37).
func (s *Service) CreatePromotedOrder(ctx context.Context, tx db.Q, tt events.TicketType, userID string) (Order, []Ticket, error) {
	now := clock.Now()
	o := NewOrder(ids.New(ids.Order), tt.OrgID, tt.EventID, userID, []Line{{TicketTypeID: tt.ID, Quantity: 1}},
		map[string]events.TicketType{tt.ID: tt}, nil, tt.TaxRateBps, now, s.hold)
	var paidAt *time.Time
	if o.Status == Paid {
		paidAt = &now
	}
	it := o.Items[0]
	o, err := s.store.InsertOrder(ctx, tx, o, paidAt)
	if err != nil {
		return o, nil, err
	}
	if tt.Seated {
		label, err := s.events.TakeFreeSeat(ctx, tx, tt.ID, o.ID, seatStatus(o))
		if err != nil {
			return o, nil, err
		}
		it.Seats = []string{label}
	}
	if err := s.store.InsertItem(ctx, tx, o.ID, it); err != nil {
		return o, nil, err
	}
	o.Items = []Item{it}
	tickets := []Ticket{}
	if o.Status == Paid {
		if tickets, err = s.issue(ctx, tx, o, it, it.Seats); err != nil {
			return o, nil, err
		}
	}
	return o, tickets, nil
}

// seatStatus is the status o's seats take: held while it is pending, sold once it is paid.
func seatStatus(o Order) string {
	if o.Status == Paid {
		return events.SeatSold
	}
	return events.SeatHeld
}

// View is an order with its tickets: the body of create and GET /api/orders/{orderId}.
// A pending order has no tickets yet (they are issued when it is paid).
type View struct {
	Order   Order    `json:"order"`
	Tickets []Ticket `json:"tickets"`
}

// idemScope names order creation in the idempotency table (keys are per user and scope).
const idemScope = "order"

// RequirePublished is the 404 step of order creation for a request with a malformed key or
// body, so its 404 comes before that 400 (such a request can be no replay, D43); Create has
// the same step for every other request. The event must exist and be published (draft,
// cancelled and unknown are all 404).
func (s *Service) RequirePublished(ctx context.Context, eventID string) error {
	_, err := s.lockPublishedEvent(ctx, s.pool, eventID) // outside a transaction the lock ends at once
	return err
}

func (s *Service) lockPublishedEvent(ctx context.Context, q db.Q, eventID string) (EventRef, error) {
	if !ids.Plausible(eventID) {
		return EventRef{}, apperr.NotFoundf("event")
	}
	e, err := s.store.LockPublishedEvent(ctx, q, eventID)
	if errors.Is(err, errNoRows) {
		return e, apperr.NotFoundf("event")
	}
	return e, err
}

// Create places buyerID's order for lines on a published event, idempotently under key,
// and returns the response to send: the new order's (201), or the stored response when
// the same request with this key already succeeded. promoCode is the optional promo code
// (nil: none, D25). The caller has authenticated buyerID (401 comes first) and checked the
// key. All in ONE transaction:
//
//  1. a replay wins (D43): if buyerID already used key with this same body and its response
//     is stored, return it at once, whatever has changed since (event cancelled, limits
//     lowered, code switched off or ended). Read-only (idem.Peek): no row, another body or a
//     request still running go on to step 2, and step 5 settles them as before. Only a body
//     that merges cleanly is looked up: no response was ever stored for one that doesn't;
//  2. lock the event row FOR SHARE (404 unless published). Every change to an event or its
//     ticket types locks that row first (piece 3, event cancel), so names, prices, limits
//     and sales windows cannot change until we commit; only the counters can. Then the 400
//     for a body that does not merge (MergeLines), after the 404 as the spec orders them;
//  3. 400 unless every line is a ticket type of this event within its max_per_order, and
//     every seat a seat of its ticket type;
//  4. with a promo code, 400 invalid_promo_code unless it is usable for these lines (read
//     without a lock: promos.Lookup);
//  5. claim the key: a request that finished meanwhile with this body is replayed, another
//     body is 409 idempotency_conflict (a concurrent copy waits here for the first, then
//     replays it: one order);
//  6. 409 sales_closed unless every line is on sale;
//  7. the inventory, as late as possible so each ticket type stays locked only briefly
//     when 50 buyers want it: lock the ticket types in ascending id order (the platform
//     lock), 409 sold_out unless every unseated line fits in remaining, then 409
//     seat_unavailable unless every seat asked for is available (read only: seats change
//     only under these locks, so the answer holds until commit; fill takes them);
//  8. with a promo code, its row lock (after the ticket types, always), the code checked
//     again, 409 promo_code_already_used, then 409 promo_code_exhausted (promos.Claim, D24:
//     after every base 409, seat_unavailable included);
//  9. price every ticket (Addendum B): discounts holds the per-ticket promo discount by
//     ticket type id, empty without a code (filled from the claimed code, eligible ticket
//     types only, never the fee); NewOrder prices each line through PriceTicket and the
//     order is free only at total 0;
//  10. insert the order row and, with a code, its redemption (promos.Record), then fill:
//     the seats asked for (HoldSeats, from the merged lines' seats), the items, the
//     counters, and for a free order its tickets and order.paid; store the response under
//     the key.
//
// Nothing that references a ticket type (items, tickets) is written before step 7: its
// foreign key check would share-lock the ticket type row and deadlock against another
// order's FOR UPDATE. Any error rolls everything back: nothing is held, nothing is
// inserted and the key stays unused (T12, T20).
func (s *Service) Create(ctx context.Context, buyerID, eventID, key string, lines []LineIn, promoCode *string) (status int, body []byte, err error) {
	merged, mergeErr := MergeLines(lines)
	code := CanonicalCode(promoCode)
	hash := idem.Hash(struct {
		EventID   string  `json:"event_id"`
		Items     []Line  `json:"items"`
		PromoCode *string `json:"promo_code,omitempty"` // omitted without a code: bodies from before B2 hash the same
	}{eventID, merged, code})
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		status, body = 0, nil // InTx may run fn again: nothing from a failed run counts
		if mergeErr == nil {
			replay, err := idem.Peek(ctx, tx, buyerID, idemScope, key, hash)
			if err != nil {
				return err
			}
			if replay != nil {
				status, body = replay.Status, replay.Body
				return nil
			}
		}
		ev, err := s.lockPublishedEvent(ctx, tx, eventID)
		if err != nil {
			return err
		}
		if mergeErr != nil {
			return mergeErr
		}
		tts, err := s.ticketTypes(ctx, tx, eventID, merged)
		if err != nil {
			return err
		}
		if err := CheckLines(eventID, merged, tts); err != nil {
			return err
		}
		if err := s.checkSeatsExist(ctx, tx, merged); err != nil {
			return err
		}
		now := clock.Now()
		var promo *promos.Promo
		if code != nil {
			p, err := s.promos.Lookup(ctx, tx, ev.OrgID, ev.ID, *code, lineTypes(merged), now)
			if err != nil {
				return err
			}
			promo = &p
		}
		replay, err := idem.Begin(ctx, tx, buyerID, idemScope, key, hash)
		if err != nil {
			return err
		}
		if replay != nil {
			status, body = replay.Status, replay.Body
			return nil
		}
		if err := CheckOnSale(merged, tts, ev.StartsAt, now); err != nil {
			return err
		}
		locked, err := s.lockTicketTypes(ctx, tx, eventID, merged)
		if err != nil {
			return err
		}
		if err := CheckRemaining(merged, locked); err != nil {
			return err
		}
		if err := s.checkSeatsAvailable(ctx, tx, merged); err != nil {
			return err
		}
		discounts := map[string]int64{} // per-ticket promo discount by ticket type id: B2 fills it; nothing else does
		if promo != nil {
			claimed, err := s.promos.Claim(ctx, tx, *promo, buyerID, lineTypes(merged), now)
			if err != nil {
				return err
			}
			claimed.FillDiscounts(discounts, locked)
			promo = &claimed
		}
		o := NewOrder(ids.New(ids.Order), ev.OrgID, ev.ID, buyerID, merged, locked, discounts, ev.TaxRateBps, now, s.hold)
		var paidAt *time.Time
		if o.Status == Paid {
			paidAt = &now
		}
		items := o.Items
		if o, err = s.store.InsertOrder(ctx, tx, o, paidAt); err != nil {
			return err
		}
		o.Items = items
		if promo != nil {
			if err := s.promos.Record(ctx, tx, *promo, buyerID, o.ID); err != nil {
				return err
			}
		}
		v, err := s.fill(ctx, tx, o)
		if err != nil {
			return err
		}
		if body, err = json.Marshal(v); err != nil {
			return err
		}
		if MayCommitAsync(o) {
			// Safe: only a pending hold (no money, no tickets) skips the disk wait. A crash loses it whole,
			// with its held units and its key (one transaction), and any later synchronous commit, such as
			// this order's pay, flushes the WAL up to and including it first.
			if err := s.store.CommitAsync(ctx, tx); err != nil {
				return err
			}
		}
		status = 201 // the only response ever stored: a failed request rolls back and keeps its key unused
		return idem.Save(ctx, tx, buyerID, idemScope, key, status, body)
	})
	return status, body, err
}

// ticketTypes reads the lines' ticket types of eventID, by id, without locking them (the
// caller holds the event row, so only their counters can change). A line whose ticket
// type is not of this event is left out, and CheckLines answers 400 for it.
func (s *Service) ticketTypes(ctx context.Context, tx db.Q, eventID string, lines []Line) (map[string]events.TicketType, error) {
	out := make(map[string]events.TicketType, len(lines))
	for _, l := range lines {
		tt, err := s.events.TicketTypeInEvent(ctx, tx, eventID, l.TicketTypeID)
		var ae *apperr.Error
		if errors.As(err, &ae) && ae.Code == apperr.NotFound {
			return out, nil // CheckLines refuses this line; nothing else to read
		}
		if err != nil {
			return nil, err
		}
		out[tt.ID] = tt
	}
	return out, nil
}

// checkSeatsExist is the last 400 step: every seat of a seated line must be a seat of its
// ticket type ("an unknown label ... returns 400 validation_error"). Seats never change
// after create, so this reads them without a lock; whether they are free is decided under
// the ticket type locks, in checkSeatsAvailable.
func (s *Service) checkSeatsExist(ctx context.Context, tx db.Q, lines []Line) error {
	for _, l := range lines {
		if !l.Seated() {
			continue
		}
		if err := s.events.CheckSeatsExist(ctx, tx, l.TicketTypeID, l.Seats); err != nil {
			return err
		}
	}
	return nil
}

// checkSeatsAvailable is the 409 seat_unavailable step, run under the ticket type locks Create
// holds, before the promo 409s (D24): every seat of a seated line must be available. It only
// reads; nothing is held. Seats change only under their ticket type's lock, so the answer
// stands until commit, and fill then takes exactly these seats (HoldSeats, which would refuse
// a taken one too).
func (s *Service) checkSeatsAvailable(ctx context.Context, tx db.Q, lines []Line) error {
	for _, l := range lines {
		if !l.Seated() {
			continue
		}
		if err := s.events.CheckSeatsAvailable(ctx, tx, l.TicketTypeID, l.Seats); err != nil {
			return err
		}
	}
	return nil
}

// lockTicketTypes locks the lines' ticket types of eventID (ascending id, the platform
// lock) and returns them by id, with fresh counters. The lock is scoped to the event in
// its SQL: another event's ticket type is never locked or returned, so nothing ever
// touches its counters (T2, T20). Every lock in this package goes through here.
func (s *Service) lockTicketTypes(ctx context.Context, tx db.Q, eventID string, lines []Line) (map[string]events.TicketType, error) {
	ttIDs := make([]string, len(lines))
	for i, l := range lines {
		ttIDs[i] = l.TicketTypeID
	}
	locked, err := s.events.LockTicketTypes(ctx, tx, eventID, ttIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]events.TicketType, len(locked))
	for _, tt := range locked {
		out[tt.ID] = tt
	}
	return out, nil
}

// fill takes a new order's units out of sale, under the ticket type locks Create holds
// (CheckRemaining has passed): its seats (409 seat_unavailable unless every seat asked for is
// available: a conditional UPDATE under the ticket type lock, so a seat is never held or sold
// twice, T33), its items, each seated one naming the seats just taken (D37: labels as
// created, seat map order), and counters (held for a pending order, sold for a paid one) and,
// when it is paid (total 0), its tickets and the order.paid webhook. Any 409 rolls the whole
// transaction back: nothing is held. The DB also refuses sold + held > quantity: the last
// line of defence (T20).
func (s *Service) fill(ctx context.Context, tx db.Q, o Order) (View, error) {
	tickets := []Ticket{}
	for i := range o.Items {
		it := &o.Items[i] // its Seats are set here, so the response and the webhook name them
		if len(it.Asked) > 0 {
			var err error
			if it.Seats, err = s.events.HoldSeats(ctx, tx, it.TicketTypeID, o.ID, it.Asked, seatStatus(o)); err != nil {
				return View{}, err
			}
		}
		if err := s.store.InsertItem(ctx, tx, o.ID, *it); err != nil {
			return View{}, err
		}
		if o.Status == Pending {
			if err := s.events.AddCounters(ctx, tx, it.TicketTypeID, 0, it.Quantity); err != nil {
				return View{}, err
			}
			continue
		}
		if err := s.events.AddCounters(ctx, tx, it.TicketTypeID, it.Quantity, 0); err != nil {
			return View{}, err
		}
		issued, err := s.issue(ctx, tx, o, *it, it.Seats)
		if err != nil {
			return View{}, err
		}
		tickets = append(tickets, issued...)
	}
	if o.Status == Paid { // a free order is paid like any other: order.paid fires (codes stripped by Emit)
		if err := s.webhooks.Emit(ctx, tx, o.OrgID, o.EventID, webhooks.OrderPaid, map[string]any{"order": o, "tickets": tickets}); err != nil {
			return View{}, err
		}
	}
	return View{Order: o, Tickets: tickets}, nil
}

// issue issues one ticket per unit of a paid order line to the buyer, status valid, each
// with a code of 128 random bits (T17). seats is nil for an unseated type, else the labels of
// the line's seats, one per ticket.
func (s *Service) issue(ctx context.Context, tx db.Q, o Order, it Item, seats []string) ([]Ticket, error) {
	if seats != nil && len(seats) != it.Quantity { // never: the seats were taken for this line
		return nil, fmt.Errorf("order %s: %d seats for %d tickets", o.ID, len(seats), it.Quantity)
	}
	codes, tids := make([]string, it.Quantity), make([]string, it.Quantity)
	for i := range codes {
		codes[i], tids[i] = ids.TicketCode(), ids.New(ids.Ticket)
	}
	return s.store.IssueTickets(ctx, tx, o, it, codes, tids, seats)
}

// MarkPaid moves buyerID's order from pending to paid inside tx, keeping only the card's
// last four digits: 409 invalid_order_state unless it is pending and its hold has not
// ended ("even if the order still shows pending a moment later"). The conditional UPDATE
// lets exactly one of any number of concurrent pays through (T20). Fulfil comes next.
func (s *Service) MarkPaid(ctx context.Context, tx db.Q, buyerID, orderID, cardLast4 string) (Order, error) {
	o, err := s.store.MarkPaid(ctx, tx, buyerID, orderID, cardLast4)
	return s.claimed(ctx, tx, o, err)
}

// MarkCancelled is the same for cancel: pending to cancelled, once. ReleaseHeld comes next.
func (s *Service) MarkCancelled(ctx context.Context, tx db.Q, buyerID, orderID string) (Order, error) {
	o, err := s.store.MarkCancelled(ctx, tx, buyerID, orderID)
	return s.claimed(ctx, tx, o, err)
}

func (s *Service) claimed(ctx context.Context, q db.Q, o Order, err error) (Order, error) {
	if errors.Is(err, errNoRows) {
		return o, apperr.New(apperr.InvalidOrderState, "the order is not pending, or its hold has ended")
	}
	return s.withItems(ctx, q, o, err)
}

// Fulfil issues the tickets of an order MarkPaid just moved to paid in tx (so it runs at
// most once per order): under the ticket type locks (order row first, then ticket types),
// each line's held units (and held seats) move to sold and one ticket per unit is issued to
// the buyer, one per seat for a seated type.
func (s *Service) Fulfil(ctx context.Context, tx db.Q, o Order) ([]Ticket, error) {
	locked, err := s.lockTicketTypes(ctx, tx, o.EventID, linesOf(o.Items))
	if err != nil {
		return nil, err
	}
	tickets := []Ticket{}
	for _, it := range o.Items {
		var seats []string
		if locked[it.TicketTypeID].Seated {
			if seats, err = s.events.SellSeats(ctx, tx, it.TicketTypeID, o.ID, it.Quantity); err != nil {
				return nil, err
			}
		}
		if err := s.events.AddCounters(ctx, tx, it.TicketTypeID, it.Quantity, -it.Quantity); err != nil {
			return nil, err
		}
		issued, err := s.issue(ctx, tx, o, it, seats)
		if err != nil {
			return nil, err
		}
		tickets = append(tickets, issued...)
	}
	return tickets, nil
}

// ReleaseHeld gives back the units a pending order holds, inside tx, through Release
// (waitlist first), and its promo code redemption, if any (Addendum B: "If the order
// expires or is cancelled before it is paid, the redemption is released"). The caller has
// already moved the order out of pending (expired or cancelled) in tx, with a conditional
// UPDATE, so this runs at most once per order. Locks: order row (the caller), ticket types,
// then the promo row. Its seats are freed after that, still under the ticket type locks, so
// Release can give each freed seat to the next person on the waitlist or leave it available.
func (s *Service) ReleaseHeld(ctx context.Context, tx db.Q, o Order) error {
	tts, err := s.lockTicketTypes(ctx, tx, o.EventID, linesOf(o.Items))
	if err != nil {
		return err
	}
	if err := s.promos.Release(ctx, tx, o.OrgID, o.ID); err != nil {
		return err
	}
	if err := s.events.FreeOrderSeats(ctx, tx, o.ID); err != nil {
		return err
	}
	for _, it := range o.Items {
		if _, err := s.releaser.Release(ctx, tx, tts[it.TicketTypeID], it.Quantity, events.FromHeld); err != nil {
			return err
		}
	}
	return nil
}

func linesOf(items []Item) []Line {
	out := make([]Line, len(items))
	for i, it := range items {
		out[i] = Line{TicketTypeID: it.TicketTypeID, Quantity: it.Quantity, Seats: it.Asked}
	}
	return out
}

// ExpireDue expires every pending order whose hold has ended, one per transaction: the
// order moves to expired and its held units are released (waitlist first). It returns how
// many it expired. Safe to run in several processes at once (SKIP LOCKED), and a restart
// loses nothing: the state is the orders table.
func (s *Service) ExpireDue(ctx context.Context) (int, error) {
	n := 0
	for {
		found := false
		err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
			found = false // InTx may run fn again: a claim from a failed run does not count
			o, err := s.store.ClaimExpired(ctx, tx)
			if errors.Is(err, errNoRows) {
				return nil
			}
			if o, err = s.withItems(ctx, tx, o, err); err != nil {
				return err
			}
			found = true
			return s.ReleaseHeld(ctx, tx, o)
		})
		if err != nil || !found {
			return n, err
		}
		n++
	}
}

// RunExpiry runs ExpireDue every interval until ctx ends (started from main). Until it
// runs, an order past expires_at can still show pending for up to one interval, but pay
// and cancel refuse it by expires_at itself.
func (s *Service) RunExpiry(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if _, err := s.ExpireDue(ctx); err != nil && ctx.Err() == nil {
			slog.Error("order expiry", "err", err.Error())
		}
	}
}

// Get is GET /api/orders/{orderId}: the order and its tickets for its buyer or an owner or
// staff member of the event's org; 404 for anyone else (scoped loader). The buyer (email is
// theirs) sees every ticket but not the code of one someone else now holds (BuyerView, D32);
// owners and staff who are not the buyer see every code.
func (s *Service) Get(ctx context.Context, userID, email, orderID string) (View, error) {
	o, a, err := s.OrderVisibleTo(ctx, s.pool, userID, orderID)
	if err != nil {
		return View{}, err
	}
	tickets, err := s.store.Tickets(ctx, s.pool, o.ID)
	if a.Buyer {
		tickets = BuyerView(tickets, email)
	}
	return View{Order: o, Tickets: tickets}, err
}

// BuyerOrder is an order in GET /api/me/orders: the order with its tickets, as its buyer
// sees them ("still show the buyer every ticket of their order", D32).
type BuyerOrder struct {
	Order
	Tickets []Ticket `json:"tickets"`
}

// BuyerOrders lists userID's orders (email is theirs), oldest first (up to fetch rows after
// seq after), each with its tickets through BuyerView.
func (s *Service) BuyerOrders(ctx context.Context, userID, email string, after int64, fetch int) ([]BuyerOrder, error) {
	list, err := s.store.BuyerOrders(ctx, s.pool, userID, after, fetch)
	if list, err = s.withItemsAll(ctx, list, err); err != nil || len(list) == 0 {
		return []BuyerOrder{}, err
	}
	orderIDs := make([]string, len(list))
	for i, o := range list {
		orderIDs[i] = o.ID
	}
	tickets, err := s.store.TicketsOf(ctx, s.pool, orderIDs)
	if err != nil {
		return nil, err
	}
	out := make([]BuyerOrder, len(list))
	for i, o := range list {
		out[i] = BuyerOrder{Order: o, Tickets: BuyerView(tickets[o.ID], email)}
	}
	return out, nil
}

// OrgOrders lists the orders for the events of orgID that userID covers (Addendum A, rule
// 8: every event for an owner or staff in no team), oldest first. The caller is a member
// (httpx.Org checked it).
func (s *Service) OrgOrders(ctx context.Context, orgID, userID string, role httpx.Role, after int64, fetch int) ([]Order, error) {
	sc, err := s.teams.ScopeFor(ctx, s.pool, orgID, userID, role)
	if err != nil {
		return nil, err
	}
	list, err := s.store.OrgOrders(ctx, s.pool, orgID, sc.All(), sc.CoveredIDs(), after, fetch)
	return s.withItemsAll(ctx, list, err)
}

// HolderTickets lists the tickets whose holder_email is email, oldest first.
func (s *Service) HolderTickets(ctx context.Context, email string, after int64, fetch int) ([]Ticket, error) {
	return s.store.HolderTickets(ctx, s.pool, email, after, fetch)
}

// withItemsAll attaches items to a page of orders in one query (no N+1).
func (s *Service) withItemsAll(ctx context.Context, list []Order, err error) ([]Order, error) {
	if err != nil || len(list) == 0 {
		return list, err
	}
	orderIDs := make([]string, len(list))
	for i, o := range list {
		orderIDs[i] = o.ID
	}
	items, err := s.store.ItemsOf(ctx, s.pool, orderIDs)
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i].Items = items[list[i].ID]
	}
	return list, nil
}
