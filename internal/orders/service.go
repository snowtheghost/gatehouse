package orders

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

type Service struct {
	pool  *pgxpool.Pool
	store Store
	hold  time.Duration // ORDER_HOLD_SECONDS
}

func NewService(pool *pgxpool.Pool, store Store, hold time.Duration) *Service {
	return &Service{pool: pool, store: store, hold: hold}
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
