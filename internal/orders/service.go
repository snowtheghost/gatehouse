package orders

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/idem"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
	"github.com/snowtheghost/gatehouse/internal/webhooks"
)

type Service struct {
	pool     *pgxpool.Pool
	store    Store
	hold     time.Duration // ORDER_HOLD_SECONDS
	events   *events.Service
	webhooks *webhooks.Service
	releaser Releaser
}

// Releaser gives inventory back to sale, waitlist first: waitlist.Service.Release, the only
// way inventory comes back. (An interface because waitlist imports orders.)
type Releaser interface {
	Release(ctx context.Context, tx db.Q, tt events.TicketType, units int, from events.Counter) ([]Order, error)
}

func NewService(pool *pgxpool.Pool, store Store, hold time.Duration) *Service {
	return &Service{pool: pool, store: store, hold: hold}
}

// Wire gives the order use cases the other domains they call. main calls it once, after
// NewService, because the waitlist service needs this service before it exists.
func (s *Service) Wire(ev *events.Service, wh *webhooks.Service, rel Releaser) {
	s.events, s.webhooks, s.releaser = ev, wh, rel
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
// buyer or an owner/staff of the event's org, else 404. Pay and cancel then answer 403
// when !access.Buyer (a member who isn't the buyer).
func (s *Service) OrderVisibleTo(ctx context.Context, q db.Q, userID, orderID string) (Order, Access, error) {
	if !ids.Plausible(orderID) {
		return Order{}, Access{}, apperr.NotFoundf("order")
	}
	o, a, err := s.store.OrderVisibleTo(ctx, q, userID, orderID)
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
// inside tx. Price > 0: pending, held until now + ORDER_HOLD_SECONDS. Price 0: paid with
// its ticket issued, no ledger entry. It does NOT touch counters: Release does that.
func (s *Service) CreatePromotedOrder(ctx context.Context, tx db.Q, tt events.TicketType, userID string) (Order, []Ticket, error) {
	now := clock.Now()
	o := Order{ID: ids.New(ids.Order), OrgID: tt.OrgID, EventID: tt.EventID, UserID: userID, TotalCents: tt.PriceCents}
	var paidAt *time.Time
	if tt.PriceCents == 0 {
		o.Status, paidAt = Paid, &now
	} else {
		exp := clock.T(now.Add(s.hold))
		o.Status, o.ExpiresAt = Pending, &exp
	}
	o, err := s.store.InsertOrder(ctx, tx, o, paidAt)
	if err != nil {
		return o, nil, err
	}
	it := Item{TicketTypeID: tt.ID, Quantity: 1, UnitPriceCents: tt.PriceCents}
	if err := s.store.InsertItem(ctx, tx, o.ID, it); err != nil {
		return o, nil, err
	}
	o.Items = []Item{it}
	tickets := []Ticket{}
	if o.Status == Paid {
		if tickets, err = s.store.IssueTickets(ctx, tx, o, it, []string{ids.TicketCode()}, []string{ids.New(ids.Ticket)}); err != nil {
			return o, nil, err
		}
	}
	return o, tickets, nil
}

// View is an order with its tickets: the body of create and GET /api/orders/{orderId}.
// A pending order has no tickets yet (they are issued when it is paid).
type View struct {
	Order   Order    `json:"order"`
	Tickets []Ticket `json:"tickets"`
}

// idemScope names order creation in the idempotency table (keys are per user and scope).
const idemScope = "order"

// RequirePublished is the 404 step of order creation, run before the body is read: the
// event must exist and be published (draft, cancelled and unknown are all 404).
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
// the same request with this key already succeeded. All in ONE transaction:
//
//  1. lock the event FOR SHARE (404 unless published), then its ticket types in ascending
//     id order (the platform lock), so concurrent orders for a ticket type run one by one;
//  2. 400 unless every line is a ticket type of this event within its max_per_order;
//  3. claim the key: a replay returns the stored response, another body is 409;
//  4. 409 sales_closed / sold_out unless every line can be filled (all or nothing);
//  5. insert the order and its items and hold the units (sold if the total is 0, with
//     tickets issued and order.paid emitted), then store the response under the key.
//
// Any error rolls everything back: nothing is held and the key stays unused (T12, T20).
func (s *Service) Create(ctx context.Context, buyerID, eventID, key string, lines []Line) (status int, body []byte, err error) {
	merged, err := MergeLines(lines)
	if err != nil {
		return 0, nil, err
	}
	hash := idem.Hash(struct {
		EventID string `json:"event_id"`
		Items   []Line `json:"items"`
	}{eventID, merged})
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		ev, err := s.lockPublishedEvent(ctx, tx, eventID)
		if err != nil {
			return err
		}
		tts, err := s.lockTicketTypes(ctx, tx, eventID, merged)
		if err != nil {
			return err
		}
		if err := CheckLines(eventID, merged, tts); err != nil {
			return err
		}
		replay, err := idem.Begin(ctx, tx, buyerID, idemScope, key, hash)
		if err != nil {
			return err
		}
		if replay != nil {
			status, body = replay.Status, replay.Body
			return nil
		}
		now := clock.Now()
		if err := CheckAvailable(merged, tts, ev.StartsAt, now); err != nil {
			return err
		}
		o := NewOrder(ids.New(ids.Order), ev.OrgID, ev.ID, buyerID, merged, tts, now, s.hold)
		v, err := s.place(ctx, tx, o, now)
		if err != nil {
			return err
		}
		if body, err = json.Marshal(v); err != nil {
			return err
		}
		status = 201 // the only response ever stored: a failed request rolls back and keeps its key unused
		return idem.Save(ctx, tx, buyerID, idemScope, key, status, body)
	})
	return status, body, err
}

// lockTicketTypes locks the lines' ticket types (ascending id, the platform lock) and
// returns those of eventID by id: a ticket type of another event is left out, so
// CheckLines refuses it (400) and nothing ever touches its counters (T2, T20).
func (s *Service) lockTicketTypes(ctx context.Context, tx db.Q, eventID string, lines []Line) (map[string]events.TicketType, error) {
	ttIDs := make([]string, len(lines))
	for i, l := range lines {
		ttIDs[i] = l.TicketTypeID
	}
	locked, err := s.events.LockTicketTypes(ctx, tx, ttIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]events.TicketType, len(locked))
	for _, tt := range locked {
		if tt.EventID == eventID {
			out[tt.ID] = tt
		}
	}
	return out, nil
}

// place stores a new order built by NewOrder, under the ticket type locks: its items, the
// counters (held for a pending order, sold for a paid one) and, when it is paid, its
// tickets and the order.paid webhook. The DB refuses sold + held > quantity (last line of
// defence against overselling).
func (s *Service) place(ctx context.Context, tx db.Q, o Order, now time.Time) (View, error) {
	var paidAt *time.Time
	if o.Status == Paid {
		paidAt = &now
	}
	items := o.Items
	o, err := s.store.InsertOrder(ctx, tx, o, paidAt)
	if err != nil {
		return View{}, err
	}
	o.Items = items
	tickets := []Ticket{}
	for _, it := range items {
		if err := s.store.InsertItem(ctx, tx, o.ID, it); err != nil {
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
		codes, tids := make([]string, it.Quantity), make([]string, it.Quantity)
		for i := range codes {
			codes[i], tids[i] = ids.TicketCode(), ids.New(ids.Ticket)
		}
		issued, err := s.store.IssueTickets(ctx, tx, o, it, codes, tids)
		if err != nil {
			return View{}, err
		}
		tickets = append(tickets, issued...)
	}
	if o.Status == Paid { // a free order is paid like any other: order.paid fires (codes stripped by Emit)
		if err := s.webhooks.Emit(ctx, tx, o.OrgID, webhooks.OrderPaid, map[string]any{"order": o, "tickets": tickets}); err != nil {
			return View{}, err
		}
	}
	return View{Order: o, Tickets: tickets}, nil
}

// ReleaseHeld gives back the units a pending order holds, inside tx, through Release
// (waitlist first). The caller has already moved the order out of pending (expired or
// cancelled) in tx, with a conditional UPDATE, so this runs at most once per order.
func (s *Service) ReleaseHeld(ctx context.Context, tx db.Q, o Order) error {
	tts, err := s.lockTicketTypes(ctx, tx, o.EventID, linesOf(o.Items))
	if err != nil {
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
		out[i] = Line{TicketTypeID: it.TicketTypeID, Quantity: it.Quantity}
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
// staff member of the event's org; 404 for anyone else (scoped loader).
func (s *Service) Get(ctx context.Context, userID, orderID string) (View, error) {
	o, _, err := s.OrderVisibleTo(ctx, s.pool, userID, orderID)
	if err != nil {
		return View{}, err
	}
	tickets, err := s.store.Tickets(ctx, s.pool, o.ID)
	return View{Order: o, Tickets: tickets}, err
}

// BuyerOrders lists userID's orders, oldest first (up to fetch rows after seq after).
func (s *Service) BuyerOrders(ctx context.Context, userID string, after int64, fetch int) ([]Order, error) {
	list, err := s.store.BuyerOrders(ctx, s.pool, userID, after, fetch)
	return s.withItemsAll(ctx, list, err)
}

// OrgOrders lists the orders for orgID's events, oldest first. The caller is a member
// (httpx.Org checked it).
func (s *Service) OrgOrders(ctx context.Context, orgID string, after int64, fetch int) ([]Order, error) {
	list, err := s.store.OrgOrders(ctx, s.pool, orgID, after, fetch)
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
