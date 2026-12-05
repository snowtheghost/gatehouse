package events

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// The seat queries of PG. Every value is a $n parameter. Each one that changes a seat runs
// under its ticket type's row lock (see seats.go), and each moves a seat only from the status
// it expects, so a seat can never be taken twice even if a caller got that wrong.

// InsertSeats inserts every seat of a new ticket type in one statement, numbered 1..n in the
// order of the created list (WITH ORDINALITY), which is the seat map's order.
func (PG) InsertSeats(ctx context.Context, q db.Q, ttID string, labels []string) error {
	_, err := q.Exec(ctx, `INSERT INTO seats (ticket_type_id, seq, label)
		SELECT $1, x.n, x.label FROM unnest($2::text[]) WITH ORDINALITY AS x(label, n)`, ttID, labels)
	return err
}

func (PG) Seats(ctx context.Context, q db.Q, ttID string, after int64, limit int) ([]Seat, error) {
	rows, err := q.Query(ctx, `SELECT seq, label, status FROM seats WHERE ticket_type_id = $1 AND seq > $2
		ORDER BY seq LIMIT $3`, ttID, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Seat, error) {
		var s Seat
		return s, r.Scan(&s.Seq, &s.Label, &s.Status)
	})
}

func (PG) CountSeats(ctx context.Context, q db.Q, ttID string, keys []string) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM seats WHERE ticket_type_id = $1 AND label_lower = ANY($2)`,
		ttID, keys).Scan(&n)
	return n, err
}

func (PG) CountAvailableSeats(ctx context.Context, q db.Q, ttID string, keys []string) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM seats WHERE ticket_type_id = $1 AND label_lower = ANY($2)
		AND status = 'available'`, ttID, keys).Scan(&n)
	return n, err
}

// labels reads the labels a data-modifying CTE named "s" returned, in seat map order.
func labels(rows pgx.Rows, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (PG) TakeSeats(ctx context.Context, q db.Q, ttID, orderID string, keys []string, status string) ([]string, error) {
	return labels(q.Query(ctx, `WITH s AS (
			UPDATE seats SET status = $4, order_id = $2
			WHERE ticket_type_id = $1 AND label_lower = ANY($3) AND status = 'available'
			RETURNING seq, label)
		SELECT label FROM s ORDER BY seq`, ttID, orderID, keys, status))
}

func (PG) TakeFirstSeat(ctx context.Context, q db.Q, ttID, orderID, status string) (string, error) {
	var label string
	err := q.QueryRow(ctx, `UPDATE seats SET status = $3, order_id = $2
		WHERE ticket_type_id = $1 AND status = 'available' AND seq = (
			SELECT seq FROM seats WHERE ticket_type_id = $1 AND status = 'available' ORDER BY seq LIMIT 1)
		RETURNING label`, ttID, orderID, status).Scan(&label)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return label, err
}

func (PG) SellSeats(ctx context.Context, q db.Q, ttID, orderID string) ([]string, error) {
	return labels(q.Query(ctx, `WITH s AS (
			UPDATE seats SET status = 'sold'
			WHERE ticket_type_id = $1 AND order_id = $2 AND status = 'held'
			RETURNING seq, label)
		SELECT label FROM s ORDER BY seq`, ttID, orderID))
}

func (PG) FreeOrderSeats(ctx context.Context, q db.Q, orderID string) (int, error) {
	tag, err := q.Exec(ctx, `UPDATE seats SET status = 'available', order_id = NULL
		WHERE order_id = $1 AND status = 'held'`, orderID)
	return int(tag.RowsAffected()), err
}

func (PG) FreeSoldSeats(ctx context.Context, q db.Q, ttID, orderID string, keys []string) (int, error) {
	tag, err := q.Exec(ctx, `UPDATE seats SET status = 'available', order_id = NULL
		WHERE ticket_type_id = $1 AND order_id = $2 AND label_lower = ANY($3) AND status = 'sold'`, ttID, orderID, keys)
	return int(tag.RowsAffected()), err
}
