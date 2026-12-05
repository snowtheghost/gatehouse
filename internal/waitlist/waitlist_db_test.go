package waitlist

// Piece 7 at the database level: join, leave and position through the service, and
// promotion through Release called exactly as order cancel, order expiry and refund call
// it (those routes are pieces 4 to 6). Spec, "Waitlist":
//   "When inventory is released (cancel, expiry, refund), the first person in line
//   automatically gets a pending order for 1 ticket, holding it for ORDER_HOLD_SECONDS.
//   They are removed from the waitlist, and a waitlist.promoted webhook fires. If the
//   ticket type's price is 0, the order is paid instead, as for any free order."
//   "Each released unit promotes one person. If a promoted order expires or is cancelled,
//   the next person in line is promoted."
//   "Released inventory goes back on public sale only when the waitlist is empty."

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/dbtest"
	"github.com/snowtheghost/gatehouse/internal/webhooks"
)

func (f fixture) join(t *testing.T, user, evt, tt string) int {
	t.Helper()
	pos, err := f.svc.Join(context.Background(), user, evt, tt)
	if err != nil {
		t.Fatalf("join: %v", err)
	}
	return pos
}

// position is the caller's place in line, or 0 when they are not on the list (404).
func (f fixture) position(t *testing.T, user, evt, tt string) int {
	t.Helper()
	pos, err := f.svc.Position(context.Background(), user, evt, tt)
	if code(err) == apperr.NotFound {
		return 0
	}
	if err != nil {
		t.Fatalf("position: %v", err)
	}
	return pos
}

// lapse ends a pending order (of event evtID) the way cancel (status cancelled) and expiry
// (status expired) do: under the ticket type's row lock, pending -> status, then Release its
// one unit from held.
func (f fixture) lapse(t *testing.T, orderID, evtID, ttID, status string) []orders.Order {
	t.Helper()
	ctx := context.Background()
	var promoted []orders.Order
	err := db.InTx(ctx, f.pool, func(tx pgx.Tx) error {
		locked, err := f.ev.LockTicketTypes(ctx, tx, evtID, []string{ttID})
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE orders SET status = $2 WHERE id = $1 AND status = 'pending'`, orderID, status)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			t.Errorf("order %s was not pending", orderID)
		}
		promoted, err = f.svc.Release(ctx, tx, locked[0], 1, events.FromHeld)
		return err
	})
	if err != nil {
		t.Fatalf("lapse: %v", err)
	}
	return promoted
}

func (f fixture) remaining(t *testing.T, tt string) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), `SELECT quantity - sold - held FROM ticket_types WHERE id = $1`, tt).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// promotedOutbox is the order ids in hook's waitlist.promoted outbox rows, oldest first.
func (f fixture) promotedOutbox(t *testing.T, hook string) []string {
	t.Helper()
	rows, err := f.pool.Query(context.Background(),
		`SELECT payload FROM webhook_events WHERE webhook_id = $1 AND type = 'waitlist.promoted' ORDER BY seq`, hook)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var p struct {
			Type string `json:"type"`
			Data struct {
				Order orders.Order `json:"order"`
			} `json:"data"`
		}
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &p); err != nil || p.Type != webhooks.WaitlistPromoted {
			t.Fatalf("payload %s: %v", raw, err)
		}
		out = append(out, p.Data.Order.ID)
	}
	return out
}

// checkPendingPromotion: one pending order for 1 ticket of tt at price, held for the hold.
func checkPendingPromotion(t *testing.T, o orders.Order, user, tt string, price int64) {
	t.Helper()
	if o.UserID != user || o.Status != orders.Pending || o.TotalCents != price ||
		len(o.Items) != 1 || o.Items[0].TicketTypeID != tt || o.Items[0].Quantity != 1 || o.ExpiresAt == nil {
		t.Fatalf("promoted order %+v, want pending 1 x %s for %s at %d", o, tt, user, price)
	}
	if hold := time.Until(o.ExpiresAt.Time); hold < 590*time.Second || hold > 600*time.Second {
		t.Fatalf("expires in %v, want ORDER_HOLD_SECONDS (600 s)", hold)
	}
}

// "Joining twice returns 409 already_on_waitlist." "Positions start at 1 and are first come,
// first served. When someone leaves ..., everyone behind them moves up. Leaving without
// being on the list returns 404." The ticket type must be the event's.
func TestJoinPositionsLeave(t *testing.T) {
	f := setup(t)
	owner := dbtest.User(t, f.pool)
	org := dbtest.Org(t, f.pool, owner)
	evt := dbtest.Event(t, f.pool, org, events.Published)
	tt := dbtest.TicketType(t, f.pool, evt, 2500, 1, 1, 0)
	other := dbtest.Event(t, f.pool, org, events.Published)
	otherTT := dbtest.TicketType(t, f.pool, other, 2500, 1, 1, 0)
	a, b, c := dbtest.User(t, f.pool), dbtest.User(t, f.pool), dbtest.User(t, f.pool)
	ctx := context.Background()

	if _, err := f.svc.Join(ctx, a, evt, otherTT); code(err) != apperr.NotFound {
		t.Fatalf("another event's ticket type: %v", err)
	}
	if _, err := f.svc.Join(ctx, a, "evt_nope", tt); code(err) != apperr.NotFound {
		t.Fatalf("unknown event: %v", err)
	}
	if got := []int{f.join(t, a, evt, tt), f.join(t, b, evt, tt), f.join(t, c, evt, tt)}; !slices.Equal(got, []int{1, 2, 3}) {
		t.Fatalf("positions %v", got)
	}
	if _, err := f.svc.Join(ctx, a, evt, tt); code(err) != apperr.AlreadyOnWaitlist {
		t.Fatalf("join twice: %v", err)
	}
	if p := f.position(t, b, other, tt); p != 0 {
		t.Fatalf("position under another event's path: %d", p)
	}
	if err := f.svc.Leave(ctx, b, other, tt); code(err) != apperr.NotFound {
		t.Fatalf("leave under another event's path: %v", err)
	}
	if err := f.svc.Leave(ctx, a, evt, tt); err != nil {
		t.Fatalf("leave: %v", err)
	}
	if got := []int{f.position(t, a, evt, tt), f.position(t, b, evt, tt), f.position(t, c, evt, tt)}; !slices.Equal(got, []int{0, 1, 2}) {
		t.Fatalf("after leave %v", got)
	}
	if err := f.svc.Leave(ctx, a, evt, tt); code(err) != apperr.NotFound {
		t.Fatalf("leave twice: %v", err)
	}
	// Rejoining goes to the back.
	if p := f.join(t, a, evt, tt); p != 3 {
		t.Fatalf("rejoin position %d", p)
	}
}

// 30 users joining at once get distinct positions 1..30, and each answer is still right
// afterwards.
func TestConcurrentJoinsGetDistinctPositions(t *testing.T) {
	f := setup(t)
	owner := dbtest.User(t, f.pool)
	org := dbtest.Org(t, f.pool, owner)
	evt := dbtest.Event(t, f.pool, org, events.Published)
	tt := dbtest.TicketType(t, f.pool, evt, 2500, 1, 0, 1)
	const n = 30
	users := make([]string, n)
	for i := range users {
		users[i] = dbtest.User(t, f.pool)
	}
	got := make([]int, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range users {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			got[i], errs[i] = f.svc.Join(context.Background(), users[i], evt, tt)
		}()
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("join %d: %v", i, err)
		}
		if p := f.position(t, users[i], evt, tt); p != got[i] {
			t.Fatalf("user %d was told %d, is at %d", i, got[i], p)
		}
	}
	sorted := slices.Sorted(slices.Values(got))
	for i, p := range sorted {
		if p != i+1 {
			t.Fatalf("positions %v, want 1..%d", sorted, n)
		}
	}
}

// Cancel and expiry of a pending order: the first in line gets a pending 1-ticket order held
// for ORDER_HOLD_SECONDS, leaves the list, waitlist.promoted fires, the rest move up and
// nothing goes back on sale.
func TestCancelOrExpiryPromotesFirstInLine(t *testing.T) {
	for _, status := range []string{orders.Cancelled, orders.Expired} {
		t.Run(status, func(t *testing.T) {
			f := setup(t)
			owner := dbtest.User(t, f.pool)
			org := dbtest.Org(t, f.pool, owner)
			hook := dbtest.Webhook(t, f.pool, org, webhooks.WaitlistPromoted)
			evt := dbtest.Event(t, f.pool, org, events.Published)
			tt := dbtest.TicketType(t, f.pool, evt, 900, 1, 0, 1)
			hold := dbtest.Order(t, f.pool, org, evt, dbtest.User(t, f.pool), orders.Pending)
			a, b := dbtest.User(t, f.pool), dbtest.User(t, f.pool)
			f.join(t, a, evt, tt)
			f.join(t, b, evt, tt)

			p := f.lapse(t, hold, evt, tt, status)
			if len(p) != 1 {
				t.Fatalf("promoted %d orders", len(p))
			}
			checkPendingPromotion(t, p[0], a, tt, 900)
			if got := []int{f.position(t, a, evt, tt), f.position(t, b, evt, tt)}; !slices.Equal(got, []int{0, 1}) {
				t.Fatalf("positions after promotion %v", got)
			}
			if r := f.remaining(t, tt); r != 0 {
				t.Fatalf("remaining %d: the unit went on sale while someone waits", r)
			}
			if got := f.promotedOutbox(t, hook); !slices.Equal(got, []string{p[0].ID}) {
				t.Fatalf("waitlist.promoted for %v, want %s", got, p[0].ID)
			}
			var st string
			var user string
			_ = f.pool.QueryRow(context.Background(), `SELECT status, user_id FROM orders WHERE id = $1`, p[0].ID).Scan(&st, &user)
			if st != orders.Pending || user != a {
				t.Fatalf("stored order %s for %s", st, user)
			}
		})
	}
}

// Refund: each released unit promotes one person; the third waiter stays, now first.
func TestRefundPromotesOnePersonPerUnit(t *testing.T) {
	f := setup(t)
	owner := dbtest.User(t, f.pool)
	org := dbtest.Org(t, f.pool, owner)
	hook := dbtest.Webhook(t, f.pool, org, webhooks.WaitlistPromoted)
	evt := dbtest.Event(t, f.pool, org, events.Published)
	tt := dbtest.TicketType(t, f.pool, evt, 500, 2, 2, 0)
	people := []string{dbtest.User(t, f.pool), dbtest.User(t, f.pool), dbtest.User(t, f.pool)}
	for _, u := range people {
		f.join(t, u, evt, tt)
	}
	p, after := f.release(t, evt, tt, 2, events.FromSold)
	if len(p) != 2 {
		t.Fatalf("promoted %d", len(p))
	}
	checkPendingPromotion(t, p[0], people[0], tt, 500)
	checkPendingPromotion(t, p[1], people[1], tt, 500)
	if counters(after) != [3]int{0, 2, 0} {
		t.Fatalf("counters %v", counters(after))
	}
	if pos := f.position(t, people[2], evt, tt); pos != 1 {
		t.Fatalf("third waiter at %d", pos)
	}
	if got := f.promotedOutbox(t, hook); !slices.Equal(got, []string{p[0].ID, p[1].ID}) {
		t.Fatalf("outbox %v", got)
	}
}

// "If the ticket type's price is 0, the order is paid instead, as for any free order":
// paid at once, its ticket issued, no hold, no ledger entry.
func TestFreeTicketTypePromotionIsPaid(t *testing.T) {
	f := setup(t)
	owner := dbtest.User(t, f.pool)
	org := dbtest.Org(t, f.pool, owner)
	hook := dbtest.Webhook(t, f.pool, org, webhooks.WaitlistPromoted)
	evt := dbtest.Event(t, f.pool, org, events.Published)
	tt := dbtest.TicketType(t, f.pool, evt, 0, 1, 1, 0)
	a := dbtest.User(t, f.pool)
	f.join(t, a, evt, tt)

	p, after := f.release(t, evt, tt, 1, events.FromSold) // a free ticket refunded
	if len(p) != 1 || p[0].UserID != a || p[0].Status != orders.Paid || p[0].ExpiresAt != nil || p[0].TotalCents != 0 {
		t.Fatalf("promoted %+v", p)
	}
	if counters(after) != [3]int{1, 0, 0} {
		t.Fatalf("counters %v", counters(after))
	}
	var tickets, ledger int
	ctx := context.Background()
	_ = f.pool.QueryRow(ctx, `SELECT count(*) FROM tickets WHERE order_id = $1 AND status = 'valid'`, p[0].ID).Scan(&tickets)
	_ = f.pool.QueryRow(ctx, `SELECT count(*) FROM ledger WHERE order_id = $1`, p[0].ID).Scan(&ledger)
	if tickets != 1 || ledger != 0 {
		t.Fatalf("tickets %d ledger %d", tickets, ledger)
	}
	if f.position(t, a, evt, tt) != 0 || !slices.Equal(f.promotedOutbox(t, hook), []string{p[0].ID}) {
		t.Fatal("not removed from the list, or no waitlist.promoted")
	}
}

// A promoted order that expires or is cancelled promotes the next person; once nobody is
// waiting, the unit goes back on public sale.
func TestLapsedPromotionPromotesNextThenPublicSale(t *testing.T) {
	f := setup(t)
	owner := dbtest.User(t, f.pool)
	org := dbtest.Org(t, f.pool, owner)
	evt := dbtest.Event(t, f.pool, org, events.Published)
	tt := dbtest.TicketType(t, f.pool, evt, 900, 1, 0, 1)
	hold := dbtest.Order(t, f.pool, org, evt, dbtest.User(t, f.pool), orders.Pending)
	a, b := dbtest.User(t, f.pool), dbtest.User(t, f.pool)
	f.join(t, a, evt, tt)
	f.join(t, b, evt, tt)

	pa := f.lapse(t, hold, evt, tt, orders.Cancelled)
	if len(pa) != 1 || pa[0].UserID != a || f.remaining(t, tt) != 0 {
		t.Fatalf("first promotion %+v", pa)
	}
	pb := f.lapse(t, pa[0].ID, evt, tt, orders.Expired) // a's promoted order expires
	if len(pb) != 1 {
		t.Fatalf("expired promotion promoted %d", len(pb))
	}
	checkPendingPromotion(t, pb[0], b, tt, 900)
	if f.position(t, b, evt, tt) != 0 || f.remaining(t, tt) != 0 {
		t.Fatal("b still listed, or the unit went on sale")
	}
	if p := f.lapse(t, pb[0].ID, evt, tt, orders.Cancelled); len(p) != 0 { // b cancels; nobody waits
		t.Fatalf("promoted from an empty list: %+v", p)
	}
	if r := f.remaining(t, tt); r != 1 {
		t.Fatalf("remaining %d, want the unit back on sale", r)
	}
}

// Five pending orders lapse at once with eight waiting: the first five are promoted, once
// each, the other three move up to 1..3, and nothing goes on sale.
func TestConcurrentLapsesPromoteEachUnitOnce(t *testing.T) {
	f := setup(t)
	owner := dbtest.User(t, f.pool)
	org := dbtest.Org(t, f.pool, owner)
	evt := dbtest.Event(t, f.pool, org, events.Published)
	tt := dbtest.TicketType(t, f.pool, evt, 900, 5, 0, 5)
	holds := make([]string, 5)
	for i := range holds {
		holds[i] = dbtest.Order(t, f.pool, org, evt, dbtest.User(t, f.pool), orders.Pending)
	}
	waiters := make([]string, 8)
	for i := range waiters {
		waiters[i] = dbtest.User(t, f.pool)
		f.join(t, waiters[i], evt, tt)
	}
	var mu sync.Mutex
	var promoted []string
	var wg sync.WaitGroup
	for _, o := range holds {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := f.lapse(t, o, evt, tt, orders.Cancelled)
			mu.Lock()
			for _, x := range p {
				promoted = append(promoted, x.UserID)
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	slices.Sort(promoted)
	want := slices.Sorted(slices.Values(waiters[:5]))
	if !slices.Equal(promoted, want) {
		t.Fatalf("promoted %v, want the first five %v", promoted, want)
	}
	for i, u := range waiters[5:] {
		if p := f.position(t, u, evt, tt); p != i+1 {
			t.Fatalf("waiter %d at %d", i+5, p)
		}
	}
	if r := f.remaining(t, tt); r != 0 {
		t.Fatalf("remaining %d", r)
	}
}
