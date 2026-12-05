package payments_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/payments"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/dbtest"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
	"github.com/snowtheghost/gatehouse/internal/teams"
	"github.com/snowtheghost/gatehouse/internal/waitlist"
	"github.com/snowtheghost/gatehouse/internal/webhooks"
)

// RefundAllTickets (for event cancel, piece 8) refunds every ticket of a paid order that is
// not void yet, checked-in ones included, in the caller's transaction: one refund ledger
// entry for their prices, tickets void, units released, order refunded, order.refunded.
// Any other order is left alone; another org's order is 404.
func TestRefundAllTickets(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	ev := events.NewService(pool, events.PG{})
	ord := orders.NewService(pool, orders.PG{}, time.Minute)
	wh := webhooks.NewService(pool, webhooks.PG{})
	wl := waitlist.NewService(pool, waitlist.PG{}, ev, ord, wh)
	tm := teams.NewService(pool, teams.PG{})
	ord.Wire(ev, wh, wl, tm)
	svc := payments.NewRefunds(pool, payments.RefundPG{}, payments.NewService(pool, payments.PG{}, ord, wh), ord, ev, wl, wh, tm)

	owner, buyer := dbtest.User(t, pool), dbtest.User(t, pool)
	org, other := dbtest.Org(t, pool, owner), dbtest.Org(t, pool, dbtest.User(t, pool))
	evt := dbtest.Event(t, pool, org, events.Published)
	tt := dbtest.TicketType(t, pool, evt, 1000, 5, 3, 0)
	hook := dbtest.Webhook(t, pool, org, webhooks.OrderRefunded)
	paid := dbtest.Order(t, pool, org, evt, buyer, orders.PartiallyRefunded)
	pending := dbtest.Order(t, pool, org, evt, buyer, orders.Pending)
	for _, st := range []string{orders.TicketValid, orders.TicketCheckedIn, orders.TicketVoid} {
		if _, err := pool.Exec(ctx, `INSERT INTO tickets (id, code, org_id, event_id, ticket_type_id, order_id, holder_email, status, price_cents)
			VALUES ($1, $2, $3, $4, $5, $6, 'b@example.com', $7, 1000)`, ids.New(ids.Ticket), ids.TicketCode(), org, evt, tt, paid, st); err != nil {
			t.Fatal(err)
		}
	}

	run := func(orgID, orderID string) error {
		return db.InTx(ctx, pool, func(tx pgx.Tx) error { return svc.RefundAllTickets(ctx, tx, orgID, orderID) })
	}
	var ae *apperr.Error
	if err := run(other, paid); !errors.As(err, &ae) || ae.Code != apperr.NotFound {
		t.Fatalf("another org's order: %v", err)
	}
	if err := run(org, paid); err != nil {
		t.Fatal(err)
	}
	if err := run(org, paid); err != nil { // refunded now: nothing left to refund
		t.Fatal(err)
	}
	if err := run(org, pending); err != nil {
		t.Fatal(err)
	}

	var status, pendingStatus string
	var valid, amount, entries, sold, outbox int
	err := pool.QueryRow(ctx, `SELECT
		(SELECT status FROM orders WHERE id = $1), (SELECT status FROM orders WHERE id = $2),
		(SELECT count(*) FROM tickets WHERE order_id = $1 AND status <> 'void'),
		(SELECT COALESCE(SUM(amount_cents), 0) FROM ledger WHERE order_id = $1 AND type = 'refund'),
		(SELECT count(*) FROM ledger WHERE org_id = $3),
		(SELECT sold FROM ticket_types WHERE id = $4),
		(SELECT count(*) FROM webhook_events WHERE webhook_id = $5 AND type = 'order.refunded')`,
		paid, pending, org, tt, hook).Scan(&status, &pendingStatus, &valid, &amount, &entries, &sold, &outbox)
	if err != nil {
		t.Fatal(err)
	}
	if status != orders.Refunded || pendingStatus != orders.Pending || valid != 0 || amount != 2000 || entries != 1 || sold != 1 || outbox != 1 {
		t.Fatalf("status %s, pending %s, %d unvoided, refunded %d in %d entries, sold %d, %d order.refunded",
			status, pendingStatus, valid, amount, entries, sold, outbox)
	}
}
