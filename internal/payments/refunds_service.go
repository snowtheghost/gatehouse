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
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
	"github.com/snowtheghost/gatehouse/internal/platform/idem"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
	"github.com/snowtheghost/gatehouse/internal/teams"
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
	teams    *teams.Service
}

func NewRefunds(pool *pgxpool.Pool, store RefundStore, pay *Service, ord *orders.Service, ev *events.Service, wl *waitlist.Service, wh *webhooks.Service, tm *teams.Service) *Refunds {
	return &Refunds{pool: pool, store: store, pay: pay, orders: ord, events: ev, waitlist: wl, webhooks: wh, teams: tm}
}

// refundIdemScope names refunds in the idempotency table (keys are per user and scope).
const refundIdemScope = "refund"

// RefundView is the body of a refund: {refund, order}.
type RefundView struct {
	Refund Refund       `json:"refund"`
	Order  orders.Order `json:"order"`
}

// Order is the scoped loader of the refund route, in the spec's error order: 404 unless the
// order is orgID's and userID covers its event, then 403 unless they lead it (mayRefund).
// The roles admit staff; this is where they are decided first. It reads without locks, so
// it only fixes the error order: Refund decides again in its transaction, under the locks
// of the caller's membership and the event (mayRefundLocked), and that is the check that counts.
func (s *Refunds) Order(ctx context.Context, orgID, orderID, userID string, role httpx.Role) (orders.Order, error) {
	o, err := s.orders.OrderInOrg(ctx, s.pool, orgID, orderID)
	if err != nil {
		return o, err
	}
	return o, s.mayRefund(ctx, s.pool, orgID, userID, role, o.EventID)
}

// mayRefund is who may refund an order of eventID (Addendum A, "Leads"; D15): 404 when
// userID does not cover the event (rule 8), 403 when they cover it but do not lead it (a
// member, staff in no team, or an event with no team); nil for its leads and every owner.
func (s *Refunds) mayRefund(ctx context.Context, q db.Q, orgID, userID string, role httpx.Role, eventID string) error {
	sc, err := s.teams.ScopeFor(ctx, q, orgID, userID, role)
	if err != nil {
		return err
	}
	ev, err := s.events.EventForScope(ctx, q, sc, orgID, eventID) // T2's scoped loader: not covered is 404
	if err != nil {
		return err
	}
	if !sc.Leads(ev.TeamID) {
		return apperr.ForbiddenErr()
	}
	return nil
}

// mayRefundLocked is mayRefund inside the refund's transaction tx, and the authoritative
// check: it locks the event row FOR SHARE first, then reads userID's scope in tx and decides
// on the locked row (404 unless they cover it, 403 unless they lead it). A team move (events
// Patch, FOR NO KEY UPDATE on the same row) either commits first, and this sees the new
// team, or waits until the refund commits: a refund never completes for an event the
// caller no longer leads when it commits. FOR SHARE, not FOR KEY SHARE, which a move would
// not wait for.
func (s *Refunds) mayRefundLocked(ctx context.Context, tx db.Q, orgID, userID string, role httpx.Role, eventID string) error {
	ev, err := s.events.ShareEvent(ctx, tx, orgID, eventID)
	if err != nil {
		return err
	}
	sc, err := s.teams.ScopeFor(ctx, tx, orgID, userID, role)
	if err != nil {
		return err
	}
	if !sc.Covers(ev.TeamID) {
		return apperr.NotFoundf("event") // hidden, not forbidden (rule 8), as EventForScope
	}
	if !sc.Leads(ev.TeamID) {
		return apperr.ForbiddenErr()
	}
	return nil
}

// LedgerScope is the 403 step of the ledger (D16): an owner or a lead gets their scope,
// staff who lead nothing (a former lead included) get 403.
func (s *Refunds) LedgerScope(ctx context.Context, orgID, userID string, role httpx.Role) (teams.Scope, error) {
	sc, err := s.teams.ScopeFor(ctx, s.pool, orgID, userID, role)
	if err == nil && !sc.LeadsAny() {
		return sc, apperr.ForbiddenErr()
	}
	return sc, err
}

// Refund refunds ticketIDs of o (orgID's, already loaded through Order) for userID, an owner
// or a lead of its event, idempotently under key, and returns the response to send: the new
// refund's (201), or the stored one when the same request with this key already succeeded.
// All in ONE transaction, so any failure refunds nothing and leaves the key unused (T12):
//
//  0. lock userID's membership row (FOR SHARE) and read its role. Removing a lead from a
//     team waits for this refund, or this refund sees them gone;
//  1. lock the event row (FOR SHARE) and decide again, against it, who may refund
//     (mayRefundLocked: 404 or 403). Moving the event to another team waits for this
//     refund, or this refund sees it moved. With step 0: never a refund authorised by a
//     lead-ship that ended before it committed, and order.refunded goes to their webhook
//     exactly when it ran. The event comes before the order, as in event cancel (event,
//     then its orders) and order creation (event, then ticket types);
//  2. lock the order row: refunds of one order run one at a time;
//  3. if the order is paid or partially_refunded, lock the named tickets of this order
//     (ascending id; after the order, so the locks stay event, order, tickets), then 400
//     unless at least one is named and every one is this order's. Before the key, so an
//     invalid list is 400 under a used key as under a fresh one ("401, 404, 403, 400, then
//     409"). It never refuses a replay: a stored refund named tickets of this order, and a
//     ticket never changes order. For any other order the tickets wait for step 5 (D9);
//  4. claim the key: a replay returns the stored response, another request is 409;
//  5. 409 invalid_order_state unless the order is paid or partially_refunded, whatever the
//     tickets (D9). After the key, so a replay of the refund that emptied the order still
//     returns its 201 (D43);
//  6. 409 already_refunded for a void ticket, 409 ticket_checked_in for a checked-in one:
//     every ticket is checked before anything changes;
//  7. refundTickets, keeping the fees (FeesKept: each ticket gets price_paid + tax back):
//     void, release, ledger entry, order status, order.refunded.
func (s *Refunds) Refund(ctx context.Context, userID, orgID string, o orders.Order, key string, ticketIDs []string) (status int, body []byte, err error) {
	orderID := o.ID
	requested := CanonicalTicketIDs(ticketIDs)
	hash := idem.Hash(struct {
		OrderID   string   `json:"order_id"`
		TicketIDs []string `json:"ticket_ids"`
	}{orderID, requested})
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		status, body = 0, nil // InTx may run fn again: nothing from a failed run counts
		role, member, err := s.store.LockMemberRole(ctx, tx, orgID, userID)
		if err != nil {
			return err
		}
		if !member {
			return apperr.NotFoundf("order")
		}
		if err := s.mayRefundLocked(ctx, tx, orgID, userID, httpx.Role(role), o.EventID); err != nil {
			return err
		}
		st, found, err := s.store.LockOrderStatus(ctx, tx, orgID, orderID)
		if err != nil {
			return err
		}
		if !found {
			return apperr.NotFoundf("order")
		}
		refundable := CheckRefundable(st)
		var tickets []RefundTicket
		if refundable == nil {
			if tickets, err = s.store.LockTickets(ctx, tx, orgID, orderID, requested); err != nil {
				return err
			}
			if err := CheckTicketsOfOrder(requested, tickets); err != nil {
				return err
			}
		}
		replay, err := idem.Begin(ctx, tx, userID, refundIdemScope, key, hash)
		if err != nil {
			return err
		}
		if replay != nil {
			status, body = replay.Status, replay.Body
			return nil
		}
		if refundable != nil {
			return refundable
		}
		if err := CheckTicketStates(tickets); err != nil {
			return err
		}
		v, err := s.refundTickets(ctx, tx, orgID, orderID, tickets, FeesKept)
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
// not void yet, checked-in ones included, as a refund does but WITH the fees (FeesReturned:
// "Cancelling an event refunds everything paid, fees included"): one refund ledger entry for
// price_paid + fee + tax of each, tickets void, inventory released, order refunded,
// order.refunded fired. For any other order it does nothing. It locks the order, then its tickets, then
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
	_, err = s.refundTickets(ctx, tx, orgID, orderID, tickets, FeesReturned)
	return err
}

// refundTickets refunds tickets (checked, not void, LOCKED, of orderID whose row is locked)
// inside tx, paying back each one RefundFor(t, returnFee): the refund row, the tickets void
// with their refunded_cents, their seats freed and their units released through Release
// (waitlist first, which may give a freed seat to the next in line) under the ticket type
// locks, ONE refund ledger entry for the sum (a new row; nothing is ever updated, T3), the
// order's new status, order.refunded.
func (s *Refunds) refundTickets(ctx context.Context, tx db.Q, orgID, orderID string, tickets []RefundTicket, returnFee bool) (RefundView, error) {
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
	refunded, amount := RefundAmounts(tickets, returnFee) // refunded[i] is tickets[i]'s refunded_cents
	ticketIDs := make([]string, len(tickets))
	for i, t := range tickets {
		ticketIDs[i] = t.ID
	}
	r := Refund{ID: ids.New(ids.Refund), OrderID: o.ID, AmountCents: amount, TicketIDs: slices.Sorted(slices.Values(ticketIDs))}
	if r, err = s.store.InsertRefund(ctx, tx, orgID, r); err != nil {
		return RefundView{}, err
	}
	voided, err := s.store.VoidTickets(ctx, tx, orgID, o.ID, r.ID, ticketIDs, refunded)
	if err != nil {
		return RefundView{}, err
	}
	if voided != len(tickets) || len(locked) != len(units) { // never: the rows are locked and were checked
		return RefundView{}, fmt.Errorf("refund %s: %d of %d tickets voided, %d of %d ticket types locked", r.ID, voided, len(tickets), len(locked), len(units))
	}
	seats := SeatsByTicketType(tickets)
	for _, tt := range locked {
		if err := s.events.FreeSoldSeats(ctx, tx, tt.ID, o.ID, seats[tt.ID]); err != nil {
			return RefundView{}, err
		}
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

// Ledger is one page of orgID's ledger as sc sees it, oldest first, with the summary of
// every entry sc sees: the whole org for an owner; for a lead, the entries whose order's
// event they lead, on every page (Addendum A: "summary covers the same entries").
func (s *Refunds) Ledger(ctx context.Context, orgID string, sc teams.Scope, after int64, fetch int) ([]LedgerEntry, LedgerSummary, error) {
	entries, err := s.store.LedgerPage(ctx, s.pool, orgID, sc.LeadsAll(), sc.LedIDs(), after, fetch)
	if err != nil {
		return nil, LedgerSummary{}, err
	}
	gross, refunded, fees, tax, err := s.store.LedgerSums(ctx, s.pool, orgID, sc.LeadsAll(), sc.LedIDs())
	return entries, NewLedgerSummary(gross, refunded, fees, tax), err
}
