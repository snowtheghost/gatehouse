package identity

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// PG is the Postgres Store.
type PG struct{}

const userCols = `seq, id, email, name, created_at`

func scanUser(row pgx.Row, extra ...any) (User, error) {
	var u User
	err := row.Scan(append([]any{&u.Seq, &u.ID, &u.Email, &u.Name, &u.CreatedAt}, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, errNoRows
	}
	return u, err
}

func (PG) CreateUser(ctx context.Context, q db.Q, u User, passwordHash string) (User, error) {
	out, err := scanUser(q.QueryRow(ctx, `INSERT INTO users (id, email, name, password_hash)
		VALUES ($1, $2, $3, $4) RETURNING `+userCols, u.ID, u.Email, u.Name, passwordHash))
	if db.IsUniqueViolation(err, "users_email_lower_key") {
		return out, errEmailTaken
	}
	return out, err
}

func (PG) CredentialsByEmail(ctx context.Context, q db.Q, email string) (User, string, error) {
	var hash string
	u, err := scanUser(q.QueryRow(ctx, `SELECT `+userCols+`, password_hash FROM users WHERE lower(email) = lower($1)`, email), &hash)
	return u, hash, err
}

func (PG) UserByID(ctx context.Context, q db.Q, id string) (User, error) {
	return scanUser(q.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1`, id))
}

func (PG) UserByEmail(ctx context.Context, q db.Q, email string) (User, error) {
	return scanUser(q.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE lower(email) = lower($1)`, email))
}

func (PG) CreateSession(ctx context.Context, q db.Q, tokenHash []byte, userID string, expiresAt time.Time) error {
	_, err := q.Exec(ctx, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, $3)`,
		tokenHash, userID, expiresAt)
	return err
}

func (PG) SessionUser(ctx context.Context, q db.Q, tokenHash []byte) (User, error) {
	return scanUser(q.QueryRow(ctx, `SELECT u.seq, u.id, u.email, u.name, u.created_at
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.revoked_at IS NULL AND s.expires_at > now()`, tokenHash))
}

func (PG) RevokeSession(ctx context.Context, q db.Q, tokenHash []byte) error {
	_, err := q.Exec(ctx, `UPDATE sessions SET revoked_at = now() WHERE token_hash = $1 AND revoked_at IS NULL`, tokenHash)
	return err
}

// LockLoginEmail serialises login attempts for one email until the transaction ends,
// so concurrent failures are all counted.
func (PG) LockLoginEmail(ctx context.Context, q db.Q, emailLower string) error {
	_, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('login:' || $1, 0))`, emailLower)
	return err
}

func (PG) RecentFailures(ctx context.Context, q db.Q, emailLower string, since time.Time) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM login_failures WHERE email_lower = $1 AND created_at > $2`,
		emailLower, since).Scan(&n)
	return n, err
}

func (PG) RecordFailure(ctx context.Context, q db.Q, emailLower string) error {
	_, err := q.Exec(ctx, `INSERT INTO login_failures (email_lower) VALUES ($1)`, emailLower)
	return err
}
