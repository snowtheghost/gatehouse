package orders_test

import (
	"context"
	"testing"
	"time"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/dbtest"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
	"github.com/snowtheghost/gatehouse/internal/webhooks"
)

// recordingStore is the real store, recording each CommitAsync and the setting it leaves
// in the transaction.
type recordingStore struct {
	orders.PG
	settings []string
}

func (r *recordingStore) CommitAsync(ctx context.Context, q db.Q) error {
	if err := r.PG.CommitAsync(ctx, q); err != nil {
		return err
	}
	var s string
	if err := q.QueryRow(ctx, `SHOW synchronous_commit`).Scan(&s); err != nil {
		return err
	}
	r.settings = append(r.settings, s)
	return nil
}

// Creating a pending order turns synchronous_commit off for its own transaction; creating a
// free order (paid at once, tickets issued) and replaying a key do not.
func TestOnlyPendingCreateCommitsAsync(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	st := &recordingStore{}
	ev := events.NewService(pool, events.PG{})
	ord := orders.NewService(pool, st, time.Minute)
	ord.Wire(ev, webhooks.NewService(pool, webhooks.PG{}), nil, nil) // Create never releases nor reads a scope
	buyer := dbtest.User(t, pool)
	org := dbtest.Org(t, pool, dbtest.User(t, pool))
	evt := dbtest.Event(t, pool, org, events.Published)
	paidTT, freeTT := dbtest.TicketType(t, pool, evt, 500, 10, 0, 0), dbtest.TicketType(t, pool, evt, 0, 10, 0, 0)

	one, two := 1, 2
	key := ids.TicketCode()
	if status, _, err := ord.Create(ctx, buyer, evt, key, []orders.LineIn{{TicketTypeID: paidTT, Quantity: &one}}, nil); err != nil || status != 201 {
		t.Fatalf("pending order: %d %v", status, err)
	}
	if len(st.settings) != 1 || st.settings[0] != "off" {
		t.Fatalf("pending order: want one async commit with the setting off, got %v", st.settings)
	}
	if status, _, err := ord.Create(ctx, buyer, evt, key, []orders.LineIn{{TicketTypeID: paidTT, Quantity: &one}}, nil); err != nil || status != 201 {
		t.Fatalf("replay: %d %v", status, err)
	}
	if status, _, err := ord.Create(ctx, buyer, evt, ids.TicketCode(), []orders.LineIn{{TicketTypeID: freeTT, Quantity: &two}}, nil); err != nil || status != 201 {
		t.Fatalf("free order: %d %v", status, err)
	}
	if len(st.settings) != 1 {
		t.Fatalf("a replay or a free order committed async: %v", st.settings)
	}
	var setting string
	if err := pool.QueryRow(ctx, `SHOW synchronous_commit`).Scan(&setting); err != nil || setting != "on" {
		t.Fatalf("outside the transaction: %q %v", setting, err)
	}
}
