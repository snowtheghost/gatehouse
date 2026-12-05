package idem

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/dbtest"
)

func TestBeginSaveReplayConflict(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	user := dbtest.User(t, pool)
	h1, h2 := Hash("a"), Hash("b")

	// a failed request does not use up the key
	err := db.InTx(ctx, pool, func(tx pgx.Tx) error {
		if r, err := Begin(ctx, tx, user, "orders", "k1", h1); r != nil || err != nil {
			t.Fatalf("first begin: %v %v", r, err)
		}
		return errors.New("request failed")
	})
	if err == nil {
		t.Fatal("want error")
	}
	// now it succeeds and is stored
	err = db.InTx(ctx, pool, func(tx pgx.Tx) error {
		r, err := Begin(ctx, tx, user, "orders", "k1", h1)
		if r != nil || err != nil {
			t.Fatalf("key was used up by a failed request: %v %v", r, err)
		}
		return Save(ctx, tx, user, "orders", "k1", 201, []byte(`{"ok":1}`))
	})
	if err != nil {
		t.Fatal(err)
	}
	// same key, same hash: replay
	_ = db.InTx(ctx, pool, func(tx pgx.Tx) error {
		r, err := Begin(ctx, tx, user, "orders", "k1", h1)
		if err != nil || r == nil || r.Status != 201 || string(r.Body) != `{"ok":1}` {
			t.Fatalf("replay: %+v %v", r, err)
		}
		return nil
	})
	// same key, different hash: 409
	_ = db.InTx(ctx, pool, func(tx pgx.Tx) error {
		_, err := Begin(ctx, tx, user, "orders", "k1", h2)
		var ae *apperr.Error
		if !errors.As(err, &ae) || ae.Code != apperr.IdempotencyConflict {
			t.Fatalf("want idempotency_conflict, got %v", err)
		}
		return nil
	})
	// keys are per user and per scope
	other := dbtest.User(t, pool)
	for _, c := range [][2]string{{other, "orders"}, {user, "refunds"}} {
		_ = db.InTx(ctx, pool, func(tx pgx.Tx) error {
			if r, err := Begin(ctx, tx, c[0], c[1], "k1", h2); r != nil || err != nil {
				t.Fatalf("%v: %v %v", c, r, err)
			}
			return nil
		})
	}
}

func TestConcurrentSameKeyDoesTheWorkOnce(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	user := dbtest.User(t, pool)
	h := Hash("same")
	var mu sync.Mutex
	work, replays := 0, 0
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := db.InTx(ctx, pool, func(tx pgx.Tx) error {
				r, err := Begin(ctx, tx, user, "orders", "k-conc", h)
				if err != nil {
					return err
				}
				mu.Lock()
				defer mu.Unlock()
				if r != nil {
					replays++
					return nil
				}
				work++
				time.Sleep(50 * time.Millisecond) // hold the key while others wait
				return Save(ctx, tx, user, "orders", "k-conc", 201, []byte(`{}`))
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if work != 1 || replays != 7 {
		t.Fatalf("work %d replays %d", work, replays)
	}
}

// Peek (D43) answers only for a finished request with the same body, never claims or
// blocks: no row, another body and a key still being worked on are all nil, and the row
// stays as it was.
func TestPeek(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	user := dbtest.User(t, pool)
	h1, h2 := Hash("a"), Hash("b")
	peek := func(hash []byte) *Replay {
		t.Helper()
		r, err := Peek(ctx, pool, user, "orders", "k-peek", hash)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := peek(h1); r != nil {
		t.Fatalf("no row: %+v", r)
	}
	// claimed and not yet saved, in a transaction still open: nil at once, without waiting
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := Begin(ctx, tx, user, "orders", "k-peek", h1); r != nil || err != nil {
		t.Fatalf("begin: %v %v", r, err)
	}
	if r := peek(h1); r != nil {
		t.Fatalf("a key being worked on: %+v", r)
	}
	if err := Save(ctx, tx, user, "orders", "k-peek", 201, []byte(`{"ok":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if r := peek(h1); r == nil || r.Status != 201 || string(r.Body) != `{"ok":1}` {
		t.Fatalf("same body: %+v", r)
	}
	if r := peek(h2); r != nil {
		t.Fatalf("another body: %+v", r)
	}
	// Begin still has the last word: the other body is 409, the same one replays
	_ = db.InTx(ctx, pool, func(tx pgx.Tx) error {
		_, err := Begin(ctx, tx, user, "orders", "k-peek", h2)
		var ae *apperr.Error
		if !errors.As(err, &ae) || ae.Code != apperr.IdempotencyConflict {
			t.Fatalf("want idempotency_conflict, got %v", err)
		}
		return nil
	})
}
