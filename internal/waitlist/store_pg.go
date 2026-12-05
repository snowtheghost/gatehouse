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

// Insert relies on the unique key (ticket_type_id, user_id): joining twice inserts nothing,
// even when two requests race.
func (PG) Insert(ctx context.Context, q db.Q, ttID, userID string) (bool, error) {
	tag, err := q.Exec(ctx, `INSERT INTO waitlist (ticket_type_id, user_id) VALUES ($1, $2)
		ON CONFLICT (ticket_type_id, user_id) DO NOTHING`, ttID, userID)
	return tag.RowsAffected() == 1, err
}

func (PG) Position(ctx context.Context, q db.Q, eventID, ttID, userID string) (int, bool, error) {
	var pos int
	err := q.QueryRow(ctx, `SELECT 1 + (SELECT count(*) FROM waitlist ahead
			WHERE ahead.ticket_type_id = w.ticket_type_id AND ahead.seq < w.seq)
		FROM waitlist w JOIN ticket_types t ON t.id = w.ticket_type_id
		WHERE w.ticket_type_id = $1 AND w.user_id = $2 AND t.event_id = $3`, ttID, userID, eventID).Scan(&pos)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return pos, err == nil, err
}

func (PG) Delete(ctx context.Context, q db.Q, eventID, ttID, userID string) (bool, error) {
	tag, err := q.Exec(ctx, `DELETE FROM waitlist w USING ticket_types t
		WHERE t.id = w.ticket_type_id AND w.ticket_type_id = $1 AND w.user_id = $2 AND t.event_id = $3`,
		ttID, userID, eventID)
	return tag.RowsAffected() == 1, err
}
