package payments_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/payments"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/dbtest"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
	"github.com/snowtheghost/gatehouse/internal/teams"
	"github.com/snowtheghost/gatehouse/internal/waitlist"
	"github.com/snowtheghost/gatehouse/internal/webhooks"
)

// A lead's refund racing the owner's move of the event to another team (Addendum A,
// "Leads": a lead refunds only orders of events they lead). The lead leads team A and is a
// plain member of team B, so once the event is in B they still see it but may not refund
// it: 403. The refund must never commit for an event its caller no longer leads by then.

type leadRace struct {
	pool                                        *pgxpool.Pool
	refunds                                     *payments.Refunds
	events                                      *events.Service
	org, owner, lead, teamB, evt, order, ticket string
}

func newLeadRace(t *testing.T) leadRace {
	t.Helper()
	pool := dbtest.Pool(t)
	ev := events.NewService(pool, events.PG{})
	ord := orders.NewService(pool, orders.PG{}, time.Minute)
	wh := webhooks.NewService(pool, webhooks.PG{})
	wl := waitlist.NewService(pool, waitlist.PG{}, ev, ord, wh)
	tm := teams.NewService(pool, teams.PG{})
	ev.WithTeams(tm)
	ord.Wire(ev, wh, wl, tm)
	r := leadRace{pool: pool, events: ev,
		refunds: payments.NewRefunds(pool, payments.RefundPG{}, payments.NewService(pool, payments.PG{}, ord, wh), ord, ev, wl, wh, tm)}

	r.owner, r.lead = dbtest.User(t, pool), dbtest.User(t, pool)
	r.org = dbtest.Org(t, pool, r.owner)
	dbtest.Member(t, pool, r.org, r.lead, "staff")
	teamA := dbtest.Team(t, pool, r.org)
	r.teamB = dbtest.Team(t, pool, r.org)
	dbtest.TeamMember(t, pool, r.org, teamA, r.lead, "lead")
	dbtest.TeamMember(t, pool, r.org, r.teamB, r.lead, "member")
	r.evt = dbtest.Event(t, pool, r.org, events.Published)
	r.exec(t, `UPDATE events SET team_id = $1 WHERE id = $2`, teamA, r.evt)
	tt := dbtest.TicketType(t, pool, r.evt, 1000, 5, 1, 0)
	r.order = dbtest.Order(t, pool, r.org, r.evt, dbtest.User(t, pool), orders.Paid)
	r.ticket = ids.New(ids.Ticket)
	r.exec(t, `INSERT INTO tickets (id, code, org_id, event_id, ticket_type_id, order_id, holder_email, status, price_cents)
		VALUES ($1, $2, $3, $4, $5, $6, 'b@example.com', 'valid', 1000)`, r.ticket, ids.TicketCode(), r.org, r.evt, tt, r.order)
	return r
}

func (r leadRace) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := r.pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// loadOrder is the route's load step (httpx pipeline): its unlocked lead check passes.
func (r leadRace) loadOrder(t *testing.T) orders.Order {
	t.Helper()
	o, err := r.refunds.Order(context.Background(), r.org, r.order, r.lead, httpx.Staff)
	if err != nil {
		t.Fatalf("load step: %v", err)
	}
	return o
}

func (r leadRace) refund(o orders.Order) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, _, err := r.refunds.Refund(context.Background(), r.lead, r.org, o, "race-"+r.order, []string{r.ticket})
		done <- err
	}()
	return done
}

// move is the owner's PATCH {"team_id": teamB} on the event.
func (r leadRace) move() <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := r.events.Patch(context.Background(), r.org, r.owner, httpx.Owner, r.evt,
			events.EventFields{TeamID: events.Opt[string]{Set: true, Value: &r.teamB}})
		done <- err
	}()
	return done
}

// hold opens a transaction that takes a row lock with lockSQL and keeps it until release:
// a gate that parks whoever needs that row next. It returns the gate's backend pid.
func (r leadRace) hold(t *testing.T, lockSQL string, arg any) (release func(), pid int) {
	t.Helper()
	ctx := context.Background()
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, lockSQL, arg); err != nil {
		t.Fatal(err)
	}
	return func() { _ = tx.Rollback(ctx) }, pid
}

// waiting reports whether some backend waits on gatePID (depth 1), or waits on a backend that
// itself waits on gatePID (depth 2).
func (r leadRace) waiting(t *testing.T, gatePID, depth int) bool {
	t.Helper()
	q := `SELECT EXISTS (SELECT 1 FROM pg_stat_activity w WHERE $1 = ANY(pg_blocking_pids(w.pid)))`
	if depth == 2 {
		q = `SELECT EXISTS (SELECT 1 FROM pg_stat_activity a JOIN pg_stat_activity w ON w.pid = ANY(pg_blocking_pids(a.pid))
			WHERE $1 = ANY(pg_blocking_pids(w.pid)))`
	}
	var ok bool
	if err := r.pool.QueryRow(context.Background(), q, gatePID).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

// until polls cond until it is true, failing the test after 10 seconds.
func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting: %s", what)
		}
	}
}

// receivedNow takes a result from done if there is one already.
func receivedNow(done <-chan error, into *error) bool {
	select {
	case *into = <-done:
		return true
	default:
		return false
	}
}

// state is the order's status, its refund count, and the event's team.
func (r leadRace) state(t *testing.T) (status string, refunds int, team string) {
	t.Helper()
	err := r.pool.QueryRow(context.Background(), `SELECT (SELECT status FROM orders WHERE id = $1),
		(SELECT count(*) FROM refunds WHERE order_id = $1), (SELECT team_id FROM events WHERE id = $2)`,
		r.order, r.evt).Scan(&status, &refunds, &team)
	if err != nil {
		t.Fatal(err)
	}
	return status, refunds, team
}

// The refund passes its lead check and then waits for its order row (the test holds it).
// Meanwhile the owner moves the event to team B. If nothing holds the event, the move
// commits while the refund waits, and the refund then commits for an event its caller no
// longer leads: the bug. With the event locked FOR SHARE before the lead check, the move
// waits for the refund: the refund completes, then the move applies.
func TestLeadRefundHoldsEventAgainstTeamMove(t *testing.T) {
	r := newLeadRace(t)
	o := r.loadOrder(t)
	release, gate := r.hold(t, `SELECT 1 FROM orders WHERE id = $1 FOR UPDATE`, r.order)
	refunded := r.refund(o)
	until(t, "the refund to wait for its order row", func() bool { return r.waiting(t, gate, 1) })

	moved := r.move()
	var moveErr, refundErr error
	movedFirst := false
	until(t, "the move to commit or to wait behind the refund", func() bool {
		movedFirst = receivedNow(moved, &moveErr)
		return movedFirst || r.waiting(t, gate, 2)
	})
	release()
	refundErr = <-refunded
	if !movedFirst {
		moveErr = <-moved
	}

	if moveErr != nil {
		t.Fatalf("move: %v", moveErr)
	}
	if movedFirst && refundErr == nil {
		t.Fatal("the event moved to a team the caller does not lead while the refund was in flight, and the refund still committed")
	}
	if refundErr != nil {
		t.Fatalf("refund: %v (it held the event, so it should complete before the move)", refundErr)
	}
	if status, n, team := r.state(t); status != orders.Refunded || n != 1 || team != r.teamB {
		t.Fatalf("order %s with %d refunds, event in team %s: want refunded, 1, then moved to %s", status, n, team, r.teamB)
	}
}

// The move wins the event row: the test parks it after it has locked the event (it holds
// team B's row, which the move's foreign-key check needs). The lead's load step still sees
// team A, but the refund then waits for the event row, sees the event in team B, which the
// lead covers and does not lead, and answers 403 with nothing refunded.
func TestLeadRefundAfterTeamMoveIsForbidden(t *testing.T) {
	r := newLeadRace(t)
	release, gate := r.hold(t, `SELECT 1 FROM teams WHERE id = $1 FOR UPDATE`, r.teamB)
	moved := r.move()
	until(t, "the move to lock the event and wait for team B", func() bool { return r.waiting(t, gate, 1) })

	o := r.loadOrder(t) // unlocked read: the move has not committed, the event is still in team A
	refunded := r.refund(o)
	var moveErr, refundErr error
	refundedFirst := false
	until(t, "the refund to finish or to wait behind the move", func() bool {
		refundedFirst = receivedNow(refunded, &refundErr)
		return refundedFirst || r.waiting(t, gate, 2)
	})
	release()
	moveErr = <-moved
	if !refundedFirst {
		refundErr = <-refunded
	}

	if moveErr != nil {
		t.Fatalf("move: %v", moveErr)
	}
	if refundedFirst {
		t.Fatalf("the refund did not wait for the event row the move holds (err %v)", refundErr)
	}
	var ae *apperr.Error
	if !errors.As(refundErr, &ae) || ae.Code != apperr.Forbidden {
		t.Fatalf("refund after the move: %v, want 403 forbidden", refundErr)
	}
	if status, n, team := r.state(t); status != orders.Paid || n != 0 || team != r.teamB {
		t.Fatalf("order %s with %d refunds, event in team %s: want paid, 0, %s", status, n, team, r.teamB)
	}
}
