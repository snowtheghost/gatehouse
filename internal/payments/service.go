package payments

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
	"github.com/snowtheghost/gatehouse/internal/webhooks"
)

type Service struct {
	pool     *pgxpool.Pool
	store    Store
	orders   *orders.Service
	webhooks *webhooks.Service
}

func NewService(pool *pgxpool.Pool, store Store, ord *orders.Service, wh *webhooks.Service) *Service {
	return &Service{pool: pool, store: store, orders: ord, webhooks: wh}
}

// buyerOrder is the access step of pay and cancel ("Pay or cancel an order | Their own
// only"): 404 unless userID may see the order (the scoped loader: its buyer, or an owner or
// staff member of the event's org), then 403 unless userID is its buyer.
func (s *Service) buyerOrder(ctx context.Context, q db.Q, userID, orderID string) (orders.Order, error) {
	o, access, err := s.orders.OrderVisibleTo(ctx, q, userID, orderID)
	if err != nil {
		return o, err
	}
	if !access.Buyer {
		return o, apperr.ForbiddenErr()
	}
	return o, nil
}

// RequireBuyer runs the 404 and 403 steps before the handler reads the body, so the
// errors come in the spec's order: 401, 404, 403, then 400.
func (s *Service) RequireBuyer(ctx context.Context, userID, orderID string) error {
	_, err := s.buyerOrder(ctx, s.pool, userID, orderID)
	return err
}

// AppendLedger writes one ledger entry inside tx (entryType EntryPayment or EntryRefund).
// It is the only place a ledger row is written; the ledger is append-only, nothing ever
// updates or deletes an entry, and the database refuses it too.
func (s *Service) AppendLedger(ctx context.Context, tx db.Q, orgID, orderID, entryType string, amountCents int64) error {
	return s.store.InsertLedger(ctx, tx, ids.New(ids.Ledger), orgID, orderID, entryType, amountCents)
}
