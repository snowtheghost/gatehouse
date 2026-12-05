package db_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/dbtest"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

// secretRow inserts a throwaway app_secrets row to lock and returns its name.
func secretRow(t *testing.T, ctx context.Context, q db.Q) string {
	t.Helper()
	name := "test_retry_" + ids.New("r")
	if _, err := q.Exec(ctx, `INSERT INTO app_secrets (name, value) VALUES ($1, '\x00')`, name); err != nil {
		t.Fatal(err)
	}
	return name
}

func lockRow(ctx context.Context, tx pgx.Tx, name string) error {
	_, err := tx.Exec(ctx, `SELECT 1 FROM app_secrets WHERE name = $1 FOR UPDATE`, name)
	return err
}

func pgErr(code string) error { return &pgconn.PgError{Code: code} }

// Two transactions lock two rows in opposite order, each taking its first lock before
// either takes its second: Postgres aborts one with 40P01. InTx runs that one again, so
// both succeed, and fn ran three times in all.
func TestInTxRetriesDeadlock(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	a, b := secretRow(t, ctx, pool), secretRow(t, ctx, pool)
	var ready sync.WaitGroup
	ready.Add(2)
	var calls [2]atomic.Int32
	run := func(i int, first, second string) error {
		return db.InTx(ctx, pool, func(tx pgx.Tx) error {
			n := calls[i].Add(1)
			if err := lockRow(ctx, tx, first); err != nil {
				return err
			}
			if n == 1 { // barrier on the first attempt only: both hold their first row
				ready.Done()
				ready.Wait()
			}
			return lockRow(ctx, tx, second)
		})
	}
	errs := make(chan error, 2)
	go func() { errs <- run(0, a, b) }()
	go func() { errs <- run(1, b, a) }()
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatalf("InTx: %v", err)
		}
	}
	if got := calls[0].Load() + calls[1].Load(); got != 3 {
		t.Fatalf("fn ran %d times in all (%d, %d), want 3: one retry for the deadlock victim", got, calls[0].Load(), calls[1].Load())
	}
}

// A serialization failure that never clears: fn runs 3 times in all, then the error is returned.
func TestInTxGivesUpAfterThreeAttempts(t *testing.T) {
	pool := dbtest.Pool(t)
	calls := 0
	err := db.InTx(context.Background(), pool, func(pgx.Tx) error { calls++; return pgErr("40001") })
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "40001" || calls != 3 {
		t.Fatalf("err %v after %d calls, want 40001 after 3", err, calls)
	}
}

// Every other error, ours or Postgres's, returns after one attempt.
func TestInTxDoesNotRetryOtherErrors(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	taken := secretRow(t, ctx, pool)
	plain := errors.New("plain")
	for name, fn := range map[string]func(tx pgx.Tx) error{
		"unique violation": func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO app_secrets (name, value) VALUES ($1, '\x00')`, taken)
			return err
		},
		"plain error": func(pgx.Tx) error { return plain },
		"apperr":      func(pgx.Tx) error { return apperr.New(apperr.SoldOut, "sold out") },
	} {
		calls := 0
		err := db.InTx(ctx, pool, func(tx pgx.Tx) error { calls++; return fn(tx) })
		if err == nil || calls != 1 {
			t.Errorf("%s: err %v after %d calls, want an error after 1", name, err, calls)
		}
	}
}

// A done ctx stops the retries at once.
func TestInTxStopsRetryingWhenCtxDone(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	err := db.InTx(ctx, pool, func(pgx.Tx) error { calls++; cancel(); return pgErr("40P01") })
	if err == nil || calls != 1 {
		t.Fatalf("err %v after %d calls, want an error after 1", err, calls)
	}
}

// InTxOnce (the webhook worker's: its fn sends HTTP) never runs fn again, even on 40P01.
func TestInTxOnceDoesNotRetryDeadlock(t *testing.T) {
	pool := dbtest.Pool(t)
	calls := 0
	err := db.InTxOnce(context.Background(), pool, func(pgx.Tx) error { calls++; return pgErr("40P01") })
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "40P01" || calls != 1 {
		t.Fatalf("err %v after %d calls, want 40P01 after 1", err, calls)
	}
}
