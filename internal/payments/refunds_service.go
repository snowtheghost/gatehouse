package payments

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/idem"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
	"github.com/snowtheghost/gatehouse/internal/waitlist"
	"github.com/snowtheghost/gatehouse/internal/webhooks"
)

// Refunds is the use cases of refunds and the ledger view (piece 6). Ledger entries are
// written only through pay.AppendLedger (piece 5).
type Refunds struct {
	pool     *pgxpool.Pool
	store    RefundStore
	pay      *Service
	orders   *orders.Service
	events   *events.Service
	waitlist *waitlist.Service
	webhooks *webhooks.Service
}

func NewRefunds(pool *pgxpool.Pool, store RefundStore, pay *Service, ord *orders.Service, ev *events.Service, wl *waitlist.Service, wh *webhooks.Service) *Refunds {
	return &Refunds{pool: pool, store: store, pay: pay, orders: ord, events: ev, waitlist: wl, webhooks: wh}
}

// refundIdemScope names refunds in the idempotency table (keys are per user and scope).
const refundIdemScope = "refund"

// RefundView is the body of a refund: {refund, order}.
type RefundView struct {
	Refund Refund       `json:"refund"`
	Order  orders.Order `json:"order"`
}

// Order is the scoped loader for /orgs/{orgId}/orders/{orderId}: 404 unless the order is orgID's.
func (s *Refunds) Order(ctx context.Context, orgID, orderID string) (orders.Order, error) {
	return s.orders.OrderInOrg(ctx, s.pool, orgID, orderID)
}

// Refund refunds ticketIDs of orderID (orgID's, already loaded through Order) for the owner
// userID, idempotently under key, and returns the response to send: the new refund's (201),
// or the stored one when the same request with this key already succeeded. All in ONE
// transaction, so any failure refunds nothing and leaves the key unused (T12):
//
//  1. lock the order row: refunds of one order run one at a time;
//  2. claim the key: a replay returns the stored response, another request is 409;
//  3. 409 invalid_order_state unless the order is paid or partially_refunded;
//  4. lock the named tickets of this order (ascending id), then 400 unless every one is
//     this order's, 409 already_refunded for a void one, 409 ticket_checked_in for a
//     checked-in one: every ticket is checked before anything changes;
//  5. refundTickets: void, release, ledger entry, order status, order.refunded.
func (s *Refunds) Refund(ctx context.Context, userID, orgID, orderID, key string, ticketIDs []string) (status int, body []byte, err error) {
	requested := CanonicalTicketIDs(ticketIDs)
	hash := idem.Hash(struct {
		OrderID   string   `json:"order_id"`
		TicketIDs []string `json:"ticket_ids"`
	}{orderID, requested})
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		st, found, err := s.store.LockOrderStatus(ctx, tx, orgID, orderID)
		if err != nil {
			return err
		}
		if !found {
			return apperr.NotFoundf("order")
		}
		replay, err := idem.Begin(ctx, tx, userID, refundIdemScope, key, hash)
		if err != nil {
			return err
		}
		if replay != nil {
			status, body = replay.Status, replay.Body
			return nil
		}
		if err := CheckRefundable(st); err != nil {
			return err
		}
		tickets, err := s.store.LockTickets(ctx, tx, orgID, orderID, requested)
		if err != nil {
			return err
		}
		if err := CheckTickets(requested, tickets); err != nil {
			return err
		}
		v, err := s.refundTickets(ctx, tx, orgID, orderID, tickets)
		if err != nil {
			return err
		}
		if body, err = json.Marshal(v); err != nil {
			return err
		}
		status = 201 // the only response ever stored: a failed request rolls back and keeps its key unused
		return idem.Save(ctx, tx, userID, refundIdemScope, key, status, body)
	})
	return status, body, err
}

// RefundAllTickets is for event cancel (piece 8), inside the caller's transaction tx: if
// orderID (orgID's) is paid or partially_refunded, it refunds every ticket of it that is
// not void yet, checked-in ones included, exactly as a refund does (one refund ledger
// entry for their prices, tickets void, inventory released, order refunded, order.refunded
// fired). For any other order it does nothing. It locks the order, then its tickets, then
// their ticket types; event cancel calls it after locking every order and every ticket type
// of the event (see events.Cancels.cancel), so those locks are re-locks and never wait.
func (s *Refunds) RefundAllTickets(ctx context.Context, tx db.Q, orgID, orderID string) error {
	st, found, err := s.store.LockOrderStatus(ctx, tx, orgID, orderID)
	if err != nil {
		return err
	}
	if !found {
		return apperr.NotFoundf("order")
	}
	if CheckRefundable(st) != nil {
		return nil
	}
	tickets, err := s.store.LockUnvoidedTickets(ctx, tx, orgID, orderID)
	if err != nil || len(tickets) == 0 {
		return err
	}
	_, err = s.refundTickets(ctx, tx, orgID, orderID, tickets)
	return err
}

// refundTickets refunds tickets (checked, not void, LOCKED, of orderID whose row is locked)
// inside tx: the refund row, the tickets void, their units released through Release
// (waitlist first) under the ticket type locks, ONE refund ledger entry for the sum of their
// prices (a new row; nothing is ever updated, T3), the order's new status, order.refunded.
func (s *Refunds) refundTickets(ctx context.Context, tx db.Q, orgID, orderID string, tickets []RefundTicket) (RefundView, error) {
	o, err := s.orders.OrderInOrg(ctx, tx, orgID, orderID)
	if err != nil {
		return RefundView{}, err
	}
	units := UnitsByTicketType(tickets)
	ttIDs := make([]string, 0, len(units))
	for id := range units {
		ttIDs = append(ttIDs, id)
	}
	locked, err := s.events.LockTicketTypes(ctx, tx, o.EventID, ttIDs)
	if err != nil {
		return RefundView{}, err
	}
	r := Refund{ID: ids.New(ids.Refund), OrderID: o.ID, AmountCents: RefundAmount(tickets), TicketIDs: make([]string, len(tickets))}
	for i, t := range tickets {
		r.TicketIDs[i] = t.ID
	}
	slices.Sort(r.TicketIDs)
	if r, err = s.store.InsertRefund(ctx, tx, orgID, r); err != nil {
		return RefundView{}, err
	}
	voided, err := s.store.VoidTickets(ctx, tx, orgID, o.ID, r.ID, r.TicketIDs)
	if err != nil {
		return RefundView{}, err
	}
	if voided != len(tickets) || len(locked) != len(units) { // never: the rows are locked and were checked
		return RefundView{}, fmt.Errorf("refund %s: %d of %d tickets voided, %d of %d ticket types locked", r.ID, voided, len(tickets), len(locked), len(units))
	}
	for _, tt := range locked {
		if _, err := s.waitlist.Release(ctx, tx, tt, units[tt.ID], events.FromSold); err != nil {
			return RefundView{}, err
		}
	}
	if err := s.pay.AppendLedger(ctx, tx, orgID, o.ID, EntryRefund, r.AmountCents); err != nil {
		return RefundView{}, err
	}
	unvoided, err := s.store.CountUnvoidedTickets(ctx, tx, orgID, o.ID)
	if err != nil {
		return RefundView{}, err
	}
	o.Status = StatusAfterRefund(unvoided)
	if err := s.store.SetOrderStatus(ctx, tx, orgID, o.ID, o.Status); err != nil {
		return RefundView{}, err
	}
	v := RefundView{Refund: r, Order: o}
	return v, s.webhooks.Emit(ctx, tx, orgID, o.EventID, webhooks.OrderRefunded, v)
}

// Ledger is one page of orgID's ledger, oldest first, with the summary of the whole org.
func (s *Refunds) Ledger(ctx context.Context, orgID string, after int64, fetch int) ([]LedgerEntry, LedgerSummary, error) {
	entries, err := s.store.LedgerPage(ctx, s.pool, orgID, after, fetch)
	if err != nil {
		return nil, LedgerSummary{}, err
	}
	gross, refunded, err := s.store.LedgerSums(ctx, s.pool, orgID)
	return entries, NewLedgerSummary(gross, refunded), err
}
