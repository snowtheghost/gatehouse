package identity

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A login waiting for a hash slot must not hold, or even ask for, a database
// connection: otherwise a login flood parks every pool connection on the slots and
// every other route stalls. No database needed: the pool refuses to connect and counts
// the attempts.
func TestLoginTakesHashSlotBeforeConnection(t *testing.T) {
	var connects atomic.Int32
	cfg, err := pgxpool.ParseConfig("postgres://unit@127.0.0.1:1/unit")
	if err != nil {
		t.Fatal(err)
	}
	cfg.BeforeConnect = func(context.Context, *pgx.ConnConfig) error {
		connects.Add(1)
		return errors.New("no database in unit tests")
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s := &Service{pool: pool, store: PG{}, dummyHash: "unused"}

	// Take every slot, as a flood of logins would.
	var releases []func()
	for range cap(hashSlots) {
		releases = append(releases, AcquireHashSlot())
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := s.Login(context.Background(), "a@b.co", "0123456789")
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("login returned while every hash slot was taken: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if n := connects.Load(); n != 0 {
		t.Fatalf("login asked for a connection %d time(s) while waiting for a hash slot", n)
	}

	for _, release := range releases {
		release()
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("login succeeded with no database")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("login still blocked after the slots were freed")
	}
	if connects.Load() == 0 {
		t.Fatal("login never asked for a connection once it had a slot")
	}
	if n := len(hashSlots); n != 0 {
		t.Fatalf("%d hash slot(s) still taken after login returned", n)
	}
}
