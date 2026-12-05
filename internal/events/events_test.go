package events

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

var errStop = errors.New("stop")

// captureQ records the SQL and args of the one Query it gets, then fails it.
type captureQ struct {
	sql  string
	args []any
}

func (c *captureQ) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errStop
}
func (c *captureQ) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	c.sql, c.args = sql, args
	return nil, errStop
}
func (c *captureQ) QueryRow(context.Context, string, ...any) pgx.Row { return nil }

// Holding or selling another event's inventory must be impossible in the SQL itself,
// even if a later caller forgets the check in Go (T2, T20).
func TestLockTicketTypesSQLIsScopedToEvent(t *testing.T) {
	q := &captureQ{}
	if _, err := (PG{}).LockTicketTypes(context.Background(), q, "evt_a", []string{"tt_1", "tt_2"}); !errors.Is(err, errStop) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(q.sql, "t.event_id = $2") || !strings.Contains(q.sql, "t.id = ANY($1)") {
		t.Fatalf("lock query not scoped to the event: %s", q.sql)
	}
	if len(q.args) != 2 || q.args[1] != "evt_a" || !slices.Equal(q.args[0].([]string), []string{"tt_1", "tt_2"}) {
		t.Fatalf("args = %#v", q.args)
	}
}

type lockStore struct {
	Store
	eventID string
	ids     []string
}

func (s *lockStore) LockTicketTypes(_ context.Context, _ db.Q, eventID string, ids []string) ([]TicketType, error) {
	s.eventID, s.ids = eventID, ids
	return nil, nil
}

func TestServiceLockTicketTypesPassesEventAndSortedIDs(t *testing.T) {
	st := &lockStore{}
	in := []string{"tt_b", "tt_a", "tt_b"}
	if _, err := NewService(nil, st).LockTicketTypes(context.Background(), nil, "evt_a", in); err != nil {
		t.Fatal(err)
	}
	if st.eventID != "evt_a" || !slices.Equal(st.ids, []string{"tt_a", "tt_b"}) {
		t.Fatalf("store got event %q ids %v", st.eventID, st.ids)
	}
	if !slices.Equal(in, []string{"tt_b", "tt_a", "tt_b"}) {
		t.Fatalf("caller's slice was modified: %v", in)
	}
}
