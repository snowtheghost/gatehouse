package waitlist

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/dbtest"
	"github.com/snowtheghost/gatehouse/internal/webhooks"
)

type fixture struct {
	pool *pgxpool.Pool
	ev   *events.Service
	svc  *Service
}

func setup(t *testing.T) fixture {
	pool := dbtest.Pool(t)
	ev := events.NewService(pool, events.PG{})
	ord := orders.NewService(pool, orders.PG{}, 600*time.Second)
	wh := webhooks.NewService(pool, webhooks.PG{})
	return fixture{pool, ev, NewService(pool, PG{}, ev, ord, wh)}
}

// release locks tt (of event evtID) and releases units in one transaction, returning the promoted orders
// and the ticket type's counters afterwards.
func (f fixture) release(t *testing.T, evtID, ttID string, units int, from events.Counter) ([]orders.Order, events.TicketType) {
	t.Helper()
	ctx := context.Background()
	var promoted []orders.Order
	err := db.InTx(ctx, f.pool, func(tx pgx.Tx) error {
		locked, err := f.ev.LockTicketTypes(ctx, tx, evtID, []string{ttID})
		if err != nil || len(locked) != 1 {
			t.Fatalf("lock: %v %d", err, len(locked))
		}
		promoted, err = f.svc.Release(ctx, tx, locked[0], units, from)
		return err
	})
	if err != nil {
		t.Fatalf("release: %v", err)
	}
	var after []events.TicketType
	_ = db.InTx(ctx, f.pool, func(tx pgx.Tx) error {
		after, err = f.ev.LockTicketTypes(ctx, tx, evtID, []string{ttID})
		return err
	})
	return promoted, after[0]
}

func counters(tt events.TicketType) [3]int { return [3]int{tt.Sold, tt.Held, tt.Remaining} }

func TestReleaseWithEmptyWaitlistReturnsUnitsToSale(t *testing.T) {
	f := setup(t)
	owner := dbtest.User(t, f.pool)
	org := dbtest.Org(t, f.pool, owner)
	evt := dbtest.Event(t, f.pool, org, events.Published)
	tt := dbtest.TicketType(t, f.pool, evt, 2500, 10, 4, 3)

	p, after := f.release(t, evt, tt, 2, events.FromHeld)
	if len(p) != 0 || counters(after) != [3]int{4, 1, 5} {
		t.Fatalf("from held: promoted %d, counters %v", len(p), counters(after))
	}
	p, after = f.release(t, evt, tt, 3, events.FromSold)
	if len(p) != 0 || counters(after) != [3]int{1, 1, 8} {
		t.Fatalf("from sold: promoted %d, counters %v", len(p), counters(after))
	}
}

func TestReleasePromotesOldestFirstAndEmits(t *testing.T) {
	f := setup(t)
	owner := dbtest.User(t, f.pool)
	org := dbtest.Org(t, f.pool, owner)
	hook := dbtest.Webhook(t, f.pool, org, webhooks.WaitlistPromoted)
	evt := dbtest.Event(t, f.pool, org, events.Published)
	tt := dbtest.TicketType(t, f.pool, evt, 2500, 3, 1, 2)
	first, second, third := dbtest.User(t, f.pool), dbtest.User(t, f.pool), dbtest.User(t, f.pool)
	for _, u := range []string{first, second, third} {
		dbtest.JoinWaitlist(t, f.pool, tt, u)
	}

	// A pending order's unit (held) goes to the oldest waiter: still held.
	p, after := f.release(t, evt, tt, 1, events.FromHeld)
	if len(p) != 1 || p[0].UserID != first || p[0].Status != orders.Pending || p[0].ExpiresAt == nil ||
		p[0].TotalCents != 2500 || len(p[0].Items) != 1 || p[0].Items[0].Quantity != 1 {
		t.Fatalf("promoted %+v", p)
	}
	if counters(after) != [3]int{1, 2, 0} {
		t.Fatalf("from held counters %v", counters(after))
	}
	// A refunded (sold) unit goes to the next waiter: sold -1, held +1.
	p, after = f.release(t, evt, tt, 1, events.FromSold)
	if len(p) != 1 || p[0].UserID != second || counters(after) != [3]int{0, 3, 0} {
		t.Fatalf("from sold: %+v %v", p, counters(after))
	}
	// Two units, one waiter left: one promotion, one unit back on sale.
	p, after = f.release(t, evt, tt, 2, events.FromHeld)
	if len(p) != 1 || p[0].UserID != third || counters(after) != [3]int{0, 2, 1} {
		t.Fatalf("mixed: %+v %v", p, counters(after))
	}

	var n int
	var payload []byte
	ctx := context.Background()
	_ = f.pool.QueryRow(ctx, `SELECT count(*) FROM webhook_events WHERE webhook_id = $1 AND type = 'waitlist.promoted'`, hook).Scan(&n)
	_ = f.pool.QueryRow(ctx, `SELECT payload FROM webhook_events WHERE webhook_id = $1 ORDER BY seq LIMIT 1`, hook).Scan(&payload)
	if n != 3 || !strings.Contains(string(payload), `"type":"waitlist.promoted"`) || !strings.Contains(string(payload), `"order":{`) {
		t.Fatalf("outbox rows %d payload %s", n, payload)
	}
	var left int
	_ = f.pool.QueryRow(ctx, `SELECT count(*) FROM waitlist WHERE ticket_type_id = $1`, tt).Scan(&left)
	if left != 0 {
		t.Fatalf("waitlist still has %d", left)
	}
}

func TestReleaseFreeTicketPromotesToPaidWithTicketAndNoCode(t *testing.T) {
	f := setup(t)
	owner := dbtest.User(t, f.pool)
	org := dbtest.Org(t, f.pool, owner)
	hook := dbtest.Webhook(t, f.pool, org, webhooks.OrderPaid, webhooks.WaitlistPromoted)
	evt := dbtest.Event(t, f.pool, org, events.Published)
	tt := dbtest.TicketType(t, f.pool, evt, 0, 2, 1, 1)
	waiter := dbtest.User(t, f.pool)
	dbtest.JoinWaitlist(t, f.pool, tt, waiter)

	p, after := f.release(t, evt, tt, 1, events.FromHeld)
	if len(p) != 1 || p[0].Status != orders.Paid || p[0].ExpiresAt != nil || counters(after) != [3]int{2, 0, 0} {
		t.Fatalf("free promotion: %+v %v", p, counters(after))
	}
	ctx := context.Background()
	var tickets, ledger int
	_ = f.pool.QueryRow(ctx, `SELECT count(*) FROM tickets WHERE order_id = $1 AND holder_email = $2 || '@example.com'`, p[0].ID, waiter).Scan(&tickets)
	_ = f.pool.QueryRow(ctx, `SELECT count(*) FROM ledger WHERE order_id = $1`, p[0].ID).Scan(&ledger)
	if tickets != 1 || ledger != 0 {
		t.Fatalf("tickets %d ledger %d", tickets, ledger)
	}
	rows, _ := f.pool.Query(ctx, `SELECT type, payload FROM webhook_events WHERE webhook_id = $1 ORDER BY seq`, hook)
	var types []string
	for rows.Next() {
		var typ string
		var payload []byte
		_ = rows.Scan(&typ, &payload)
		types = append(types, typ)
		if strings.Contains(string(payload), `"code"`) {
			t.Fatalf("ticket code in webhook: %s", payload)
		}
	}
	if strings.Join(types, ",") != "waitlist.promoted,order.paid" {
		t.Fatalf("emitted %v", types)
	}
}

func TestReleaseNeverPromotesForCancelledEvent(t *testing.T) {
	f := setup(t)
	owner := dbtest.User(t, f.pool)
	org := dbtest.Org(t, f.pool, owner)
	evt := dbtest.Event(t, f.pool, org, events.Cancelled)
	tt := dbtest.TicketType(t, f.pool, evt, 2500, 2, 2, 0)
	dbtest.JoinWaitlist(t, f.pool, tt, dbtest.User(t, f.pool))
	p, after := f.release(t, evt, tt, 2, events.FromSold)
	if len(p) != 0 || counters(after) != [3]int{0, 0, 2} {
		t.Fatalf("cancelled: %+v %v", p, counters(after))
	}
}
