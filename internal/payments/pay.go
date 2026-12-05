package payments

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/webhooks"
)

// Pay is POST /api/orders/{orderId}/pay: userID pays their order with card. All in ONE
// transaction:
//
//  1. 404 unless userID may see the order, 403 unless it is theirs (buyerOrder);
//  2. pending -> paid with card_last4, 409 invalid_order_state unless the order is pending
//     and its hold has not ended (MarkPaid: a conditional UPDATE, so of any number of
//     concurrent pays exactly one gets through: one charge, one set of tickets, ever);
//  3. a declined card is 402 payment_declined: the transaction rolls back step 2, so the
//     order stays pending and nothing of the card is stored;
//  4. under the ticket type locks, held -> sold and one ticket per unit (Fulfil), ONE
//     payment ledger entry for the order total, and order.paid (Emit strips ticket codes).
func (s *Service) Pay(ctx context.Context, userID, orderID string, card Card) (orders.View, error) {
	var v orders.View
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		o, err := s.buyerOrder(ctx, tx, userID, orderID)
		if err != nil {
			return err
		}
		if o, err = s.orders.MarkPaid(ctx, tx, userID, o.ID, card.Last4); err != nil {
			return err
		}
		if card.Declined {
			return apperr.New(apperr.PaymentDeclined, "the card was declined") // rolls back: the order stays pending
		}
		tickets, err := s.orders.Fulfil(ctx, tx, o)
		if err != nil {
			return err
		}
		if err := s.AppendLedger(ctx, tx, o.OrgID, o.ID, EntryPayment, o.TotalCents); err != nil {
			return err
		}
		v = orders.View{Order: o, Tickets: tickets}
		return s.webhooks.Emit(ctx, tx, o.OrgID, o.EventID, webhooks.OrderPaid, map[string]any{"order": o, "tickets": tickets})
	})
	return v, err
}
