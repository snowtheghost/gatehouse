package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/dbtest"
)

// countingSender answers 200 and counts sends per event id; block, when set, holds every
// send until it is closed.
type countingSender struct {
	mu    sync.Mutex
	sent  map[string]int
	block chan struct{}
}

func (c *countingSender) Send(_ context.Context, _ string, _ int64, _ string, body []byte) *int {
	if c.block != nil {
		<-c.block
	}
	var p Payload
	_ = json.Unmarshal(body, &p)
	c.mu.Lock()
	c.sent[p.ID]++
	c.mu.Unlock()
	ok := 200
	return &ok
}

func dbService(t *testing.T) (*pgxpool.Pool, *Service, *countingSender) {
	pool := dbtest.Pool(t)
	s := NewService(pool, PG{})
	cs := &countingSender{sent: map[string]int{}}
	s.sender = cs
	return pool, s, cs
}

func emit(t *testing.T, pool *pgxpool.Pool, s *Service, orgID, eventType string, data any) {
	t.Helper()
	ctx := context.Background()
	// no event: only owners' webhooks receive it, and every webhook these tests seed is an owner's
	if err := db.InTx(ctx, pool, func(tx pgx.Tx) error { return s.Emit(ctx, tx, orgID, "", eventType, data) }); err != nil {
		t.Fatal(err)
	}
}

func outboxPayloads(t *testing.T, pool *pgxpool.Pool, webhookID string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT payload FROM webhook_events WHERE webhook_id = $1 ORDER BY seq`, webhookID)
	if err != nil {
		t.Fatal(err)
	}
	ps, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = string(p)
	}
	return out
}

// Emit writes one row per subscribed webhook of the org only, sharing one event id, with
// every ticket code stripped (T17).
func TestEmitFansOutToSubscribersOnlyWithoutCodes(t *testing.T) {
	pool, s, _ := dbService(t)
	org := dbtest.Org(t, pool, dbtest.User(t, pool))
	other := dbtest.Org(t, pool, dbtest.User(t, pool))
	paidA := dbtest.Webhook(t, pool, org, OrderPaid)
	paidB := dbtest.Webhook(t, pool, org, OrderPaid, OrderRefunded)
	refundOnly := dbtest.Webhook(t, pool, org, OrderRefunded)
	otherOrg := dbtest.Webhook(t, pool, other, OrderPaid)

	data := map[string]any{"order": map[string]any{"id": "ord_x"},
		"tickets": []map[string]any{{"id": "tkt_1", "code": "SECRETCODE1"}, {"id": "tkt_2", "code": "SECRETCODE2"}}}
	emit(t, pool, s, org, OrderPaid, data)

	a, b := outboxPayloads(t, pool, paidA), outboxPayloads(t, pool, paidB)
	if len(a) != 1 || len(b) != 1 || len(outboxPayloads(t, pool, refundOnly)) != 0 || len(outboxPayloads(t, pool, otherOrg)) != 0 {
		t.Fatalf("fan-out wrong: %d %d", len(a), len(b))
	}
	if a[0] != b[0] {
		t.Fatalf("one logical event must share its body and id: %s vs %s", a[0], b[0])
	}
	if strings.Contains(a[0], "SECRETCODE") || strings.Contains(a[0], `"code"`) {
		t.Fatalf("ticket code leaked: %s", a[0])
	}
	var p Payload
	if err := json.Unmarshal([]byte(a[0]), &p); err != nil || p.Type != OrderPaid || !strings.HasPrefix(p.ID, "whevt_") || !strings.Contains(a[0], `"tkt_2"`) {
		t.Fatalf("payload wrong: %s", a[0])
	}
}

// 40 workers race over 30 due rows: each row is sent exactly once and recorded once.
func TestDeliverNextSendsEachRowOnceUnderConcurrency(t *testing.T) {
	pool, s, cs := dbService(t)
	org := dbtest.Org(t, pool, dbtest.User(t, pool))
	hook := dbtest.Webhook(t, pool, org, OrderPaid)
	for i := 0; i < 30; i++ {
		emit(t, pool, s, org, OrderPaid, map[string]any{"n": i})
	}
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				found, err := s.DeliverNext(context.Background())
				if err != nil {
					t.Error(err)
					return
				}
				if !found {
					return
				}
			}
		}()
	}
	wg.Wait()

	var pending, delivered, attempts int
	if err := pool.QueryRow(context.Background(), `SELECT
		count(*) FILTER (WHERE status = 'pending'), count(*) FILTER (WHERE status = 'delivered'),
		(SELECT count(*) FROM webhook_deliveries WHERE webhook_id = $1)
		FROM webhook_events WHERE webhook_id = $1`, hook).Scan(&pending, &delivered, &attempts); err != nil {
		t.Fatal(err)
	}
	if pending != 0 || delivered != 30 || attempts != 30 {
		t.Fatalf("pending %d delivered %d attempts %d, want 0 30 30", pending, delivered, attempts)
	}
	for _, p := range outboxPayloads(t, pool, hook) {
		var pl Payload
		_ = json.Unmarshal([]byte(p), &pl)
		if cs.sent[pl.ID] != 1 {
			t.Fatalf("event %s sent %d times", pl.ID, cs.sent[pl.ID])
		}
	}
}

// Deleting a webhook while one of its deliveries is in flight waits for it, then removes
// the webhook and everything queued for it: no deadlock, no error, nothing sent after.
func TestDeleteDuringInFlightDelivery(t *testing.T) {
	pool, s, cs := dbService(t)
	for found := true; found; { // drain rows other tests left due, so the next claim is ours
		var err error
		if found, err = s.DeliverNext(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	cs.block = make(chan struct{})
	org := dbtest.Org(t, pool, dbtest.User(t, pool))
	hook := dbtest.Webhook(t, pool, org, OrderPaid)
	emit(t, pool, s, org, OrderPaid, map[string]any{"n": 1})
	emit(t, pool, s, org, OrderPaid, map[string]any{"n": 2})

	sendErr := make(chan error, 1)
	go func() { _, err := s.DeliverNext(context.Background()); sendErr <- err }()
	time.Sleep(300 * time.Millisecond) // the worker holds the row and is blocked in Send
	delErr := make(chan error, 1)
	go func() { delErr <- s.Delete(context.Background(), org, hook) }()
	time.Sleep(300 * time.Millisecond)
	select {
	case err := <-delErr:
		t.Fatalf("delete returned before the in-flight delivery finished: %v", err)
	default:
	}
	close(cs.block)
	if err := <-sendErr; err != nil {
		t.Fatalf("delivery: %v", err)
	}
	if err := <-delErr; err != nil {
		t.Fatalf("delete: %v", err)
	}
	var left int
	_ = pool.QueryRow(context.Background(), `SELECT count(*) FROM webhook_events WHERE webhook_id = $1`, hook).Scan(&left)
	if left != 0 {
		t.Fatalf("%d outbox rows left after delete", left)
	}
	if _, err := s.WebhookInOrg(context.Background(), pool, org, hook); err == nil {
		t.Fatal("webhook still there")
	}
}

// deadlockOnRecord fails every RecordAttempt with a deadlock, as Postgres would.
type deadlockOnRecord struct{ PG }

func (deadlockOnRecord) RecordAttempt(context.Context, db.Q, Job, string, int, *int, string, time.Duration) error {
	return &pgconn.PgError{Code: "40P01"}
}

// A deadlock after the send must not send again: DeliverNext runs its transaction once
// (db.InTxOnce), so the receiver gets one request and the row stays pending for later.
func TestDeliverNextSendsOnceEvenOnDeadlock(t *testing.T) {
	pool, s, cs := dbService(t)
	for found := true; found; { // drain rows other tests left due, so the next claim is ours
		var err error
		if found, err = s.DeliverNext(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	cs.sent = map[string]int{} // count only what follows
	org := dbtest.Org(t, pool, dbtest.User(t, pool))
	hook := dbtest.Webhook(t, pool, org, OrderPaid)
	emit(t, pool, s, org, OrderPaid, map[string]any{"n": 1})
	s.store = deadlockOnRecord{}
	_, err := s.DeliverNext(context.Background())
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "40P01" {
		t.Fatalf("err %v, want the 40P01", err)
	}
	total := 0
	for _, n := range cs.sent {
		total += n
	}
	if total != 1 {
		t.Fatalf("sent %d times, want once", total)
	}
	s.store = PG{}
	if err := s.Delete(context.Background(), org, hook); err != nil { // its pending row goes with it
		t.Fatal(err)
	}
}
