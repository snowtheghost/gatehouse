// Package dbtest is test support for store and helper tests that need Postgres. Tests
// using it are skipped unless GATEHOUSE_TEST_DATABASE_URL points at a migrated database
// (e.g. the compose db through a tunnel). Seeds use fresh random ids, so tests can run in
// parallel on a shared database.
package dbtest

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

// Pool returns a pool on the test database (migrated), or skips the test.
func Pool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("GATEHOUSE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("GATEHOUSE_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, url, 10)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

func exec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

func User(t *testing.T, pool *pgxpool.Pool) string {
	id := ids.New(ids.User)
	exec(t, pool, `INSERT INTO users (id, email, name, password_hash) VALUES ($1, $1 || '@example.com', 'Seed', 'x')`, id)
	return id
}

// Org creates an org with ownerID as owner.
func Org(t *testing.T, pool *pgxpool.Pool, ownerID string) string {
	id := ids.New(ids.Org)
	exec(t, pool, `INSERT INTO orgs (id, name, slug) VALUES ($1, 'Seed', replace($1, '_', '-'))`, id)
	Member(t, pool, id, ownerID, "owner")
	return id
}

func Member(t *testing.T, pool *pgxpool.Pool, orgID, userID, role string) {
	exec(t, pool, `INSERT INTO memberships (org_id, user_id, role) VALUES ($1, $2, $3)`, orgID, userID, role)
}

// Team creates a root team of orgID.
func Team(t *testing.T, pool *pgxpool.Pool, orgID string) string {
	id := ids.New("team") // the prefix teams.Service.Create uses (teams.idPrefix)
	exec(t, pool, `INSERT INTO teams (id, org_id, name) VALUES ($1, $2, 'Seed')`, id, orgID)
	return id
}

// TeamMember adds userID (already a member of orgID) to teamID as role ("lead" or "member").
func TeamMember(t *testing.T, pool *pgxpool.Pool, orgID, teamID, userID, role string) {
	exec(t, pool, `INSERT INTO team_members (team_id, org_id, user_id, role) VALUES ($1, $2, $3, $4)`, teamID, orgID, userID, role)
}

func Event(t *testing.T, pool *pgxpool.Pool, orgID, status string) string {
	id := ids.New(ids.Event)
	start := time.Now().Add(30 * 24 * time.Hour)
	exec(t, pool, `INSERT INTO events (id, org_id, title, timezone, starts_at, ends_at, starts_at_local, ends_at_local, status)
		VALUES ($1, $2, 'Seed', 'UTC', $3, $4, 'x', 'y', $5)`, id, orgID, start, start.Add(time.Hour), status)
	return id
}

func TicketType(t *testing.T, pool *pgxpool.Pool, eventID string, price int64, qty, sold, held int) string {
	id := ids.New(ids.TicketTyp)
	exec(t, pool, `INSERT INTO ticket_types (id, event_id, name, price_cents, quantity, sold, held)
		VALUES ($1, $2, 'GA', $3, $4, $5, $6)`, id, eventID, price, qty, sold, held)
	return id
}

func Order(t *testing.T, pool *pgxpool.Pool, orgID, eventID, userID, status string) string {
	id := ids.New(ids.Order)
	exec(t, pool, `INSERT INTO orders (id, org_id, event_id, user_id, status, total_cents) VALUES ($1, $2, $3, $4, $5, 0)`,
		id, orgID, eventID, userID, status)
	return id
}

func Webhook(t *testing.T, pool *pgxpool.Pool, orgID string, events ...string) string {
	id := ids.New(ids.Webhook)
	exec(t, pool, `INSERT INTO webhooks (id, org_id, url, events, secret) VALUES ($1, $2, 'http://example.com/h', $3, 's')`,
		id, orgID, events)
	return id
}

func JoinWaitlist(t *testing.T, pool *pgxpool.Pool, ttID, userID string) {
	exec(t, pool, `INSERT INTO waitlist (ticket_type_id, user_id) VALUES ($1, $2)`, ttID, userID)
}
