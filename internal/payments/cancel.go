package payments

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// Cancel is POST /api/orders/{orderId}/cancel: userID cancels their pending order. In ONE
// transaction: 404 / 403 (buyerOrder); pending -> cancelled, 409 invalid_order_state unless
// the order is pending and its hold has not ended (MarkCancelled, a conditional UPDATE, so
// it happens once); then its held units come back at once through Release, waitlist first
// (ReleaseHeld).
func (s *Service) Cancel(ctx context.Context, userID, orderID string) (orders.Order, error) {
	var out orders.Order
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		o, err := s.buyerOrder(ctx, tx, userID, orderID)
		if err != nil {
			return err
		}
		if out, err = s.orders.MarkCancelled(ctx, tx, userID, o.ID); err != nil {
			return err
		}
		return s.orders.ReleaseHeld(ctx, tx, out)
	})
	return out, err
}
