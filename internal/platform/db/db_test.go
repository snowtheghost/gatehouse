package db_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/dbtest"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

func TestLedgerIsAppendOnly(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	user := dbtest.User(t, pool)
	org := dbtest.Org(t, pool, user)
	evt := dbtest.Event(t, pool, org, "published")
	ord := dbtest.Order(t, pool, org, evt, user, "paid")
	id := ids.New(ids.Ledger)
	if _, err := pool.Exec(ctx, `INSERT INTO ledger (id, org_id, order_id, type, amount_cents) VALUES ($1, $2, $3, 'payment', 100)`,
		id, org, ord); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE ledger SET amount_cents = 1 WHERE id = $1`, id); err == nil {
		t.Fatal("UPDATE allowed")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM ledger WHERE id = $1`, id); err == nil {
		t.Fatal("DELETE allowed")
	}
}

func TestNoOversellCheck(t *testing.T) {
	pool := dbtest.Pool(t)
	user := dbtest.User(t, pool)
	evt := dbtest.Event(t, pool, dbtest.Org(t, pool, user), "published")
	tt := dbtest.TicketType(t, pool, evt, 100, 2, 1, 1)
	if _, err := pool.Exec(context.Background(), `UPDATE ticket_types SET sold = sold + 1 WHERE id = $1`, tt); err == nil {
		t.Fatal("sold + held > quantity allowed")
	}
}

// Open makes every pooled connection plan each statement with its real values, so a
// prepared statement never runs on Postgres's generic plan (see Open).
func TestPooledConnectionsForceCustomPlans(t *testing.T) {
	pool := dbtest.Pool(t)
	var mode string
	if err := pool.QueryRow(context.Background(), `SHOW plan_cache_mode`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "force_custom_plan" {
		t.Fatalf("plan_cache_mode = %q, want force_custom_plan", mode)
	}
}

func TestSecretIsStable(t *testing.T) {
	pool := dbtest.Pool(t)
	a, err := db.Secret(context.Background(), pool, "test_secret")
	if err != nil || len(a) != 32 {
		t.Fatal(err)
	}
	b, _ := db.Secret(context.Background(), pool, "test_secret")
	if !bytes.Equal(a, b) {
		t.Fatal("secret changed")
	}
}
