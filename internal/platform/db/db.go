// Package db owns the connection pool, the transaction helper, migrations and the app secret.
package db

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

// Q is what store methods take: a pool or a transaction. Services pass the tx they
// opened, so several stores (even across domains) can share one transaction.
type Q interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Open connects a pool and checks it answers.
func Open(ctx context.Context, url string, maxConns int32) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err) // pgx never echoes the password
	}
	cfg.MaxConns = maxConns
	// Plan every statement with its real parameter values. pgx prepares each query once per
	// connection, and after five runs Postgres may switch it to one generic plan made without
	// the values. On a database holding many small orgs and one big one, that generic plan
	// for the ledger summary loops over every ledger row of the org once per order: seconds
	// per request instead of milliseconds. Needs Postgres 12+ (compose runs 17).
	cfg.ConnConfig.RuntimeParams["plan_cache_mode"] = "force_custom_plan"
	return pgxpool.NewWithConfig(ctx, cfg)
}

// maxAttempts bounds InTx: the first run of fn and at most two retries.
const maxAttempts = 3

// InTx is InTxOnce, run again from the start when Postgres aborts the transaction with a
// deadlock (40P01) or a serialization failure (40001): at most maxAttempts runs in all,
// a pause of 1-10 ms between them, none once ctx is done. Every other error returns at once.
// A retry starts clean only because rollback undoes all fn did, so fn must not reach
// outside the database (no HTTP, no channel sends, no in-memory state), and every outer
// variable fn sets must be set afresh on each run. A fn that does reach out uses InTxOnce.
func InTx(ctx context.Context, pool *pgxpool.Pool, fn func(tx pgx.Tx) error) error {
	for attempt := 1; ; attempt++ {
		err := InTxOnce(ctx, pool, fn)
		if attempt == maxAttempts || !retryable(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Millisecond + rand.N(9*time.Millisecond)): // jitter only, not a secret: math/rand is fine
		}
	}
}

// retryable reports whether err is a Postgres deadlock or serialization failure: the
// server has already aborted the transaction, so running it again from the start is safe.
func retryable(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (pg.Code == "40P01" || pg.Code == "40001")
}

// InTxOnce runs fn inside one READ COMMITTED transaction: commit if fn returns nil,
// roll back otherwise (and on panic). Correctness comes from row locks taken inside fn
// (SELECT ... FOR UPDATE, conditional UPDATEs), never from the isolation level.
func InTxOnce(ctx context.Context, pool *pgxpool.Pool, fn func(tx pgx.Tx) error) (err error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			panic(p)
		}
		if err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
	}()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// IsUniqueViolation reports whether err is a unique-constraint violation, optionally
// on the named constraint (pass "" for any).
func IsUniqueViolation(err error, constraint string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505" && (constraint == "" || pg.ConstraintName == constraint)
}

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrate applies every embedded migrations/*.sql not yet recorded in schema_migrations,
// in filename order, each in its own transaction, under an advisory lock so two app
// processes never migrate at once. Later pieces add files named NNNN_pX_<what>.sql.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(727274)`); err != nil {
		return err
	}
	defer conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(727274)`)
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	names, err := fs.Glob(migrationFiles, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		var done bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`, name).Scan(&done); err != nil {
			return err
		}
		if done {
			continue
		}
		sqlText, err := migrationFiles.ReadFile(name)
		if err != nil {
			return err
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(sqlText)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("migration %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, name); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Secret returns the named app secret, generating 32 random bytes and storing them on
// first use, so it survives restarts and is the same for every process.
func Secret(ctx context.Context, q Q, name string) ([]byte, error) {
	if _, err := q.Exec(ctx, `INSERT INTO app_secrets (name, value) VALUES ($1, $2) ON CONFLICT (name) DO NOTHING`,
		name, ids.Secret(32)); err != nil {
		return nil, err
	}
	var v []byte
	err := q.QueryRow(ctx, `SELECT value FROM app_secrets WHERE name = $1`, name).Scan(&v)
	return v, err
}
