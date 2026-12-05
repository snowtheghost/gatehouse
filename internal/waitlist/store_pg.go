package waitlist

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// PG is the Postgres Store.
type PG struct{}

// PopFirst runs under the ticket type's row lock (held by Release's caller), so pops for
// one ticket type are serialised; SKIP LOCKED only skips an entry being removed by a
// concurrent leave.
func (PG) PopFirst(ctx context.Context, q db.Q, ttID string) (string, bool, error) {
	var userID string
	err := q.QueryRow(ctx, `DELETE FROM waitlist WHERE seq = (
			SELECT seq FROM waitlist WHERE ticket_type_id = $1 ORDER BY seq LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING user_id`, ttID).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return userID, err == nil, err
}

func (PG) EventStatus(ctx context.Context, q db.Q, ttID string) (string, error) {
	var st string
	err := q.QueryRow(ctx, `SELECT e.status FROM ticket_types t JOIN events e ON e.id = t.event_id WHERE t.id = $1`, ttID).Scan(&st)
	return st, err
}
