package checkin

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// PG is the Postgres Store.
type PG struct{}

const ticketCols = `t.seq, t.id, t.order_id, t.event_id, t.ticket_type_id, t.holder_email, t.holder_name,
	t.status, t.price_cents, t.fee_cents, t.tax_cents, t.refunded_cents, t.checked_in_at, t.transfer_count, t.created_at, t.seat`

func scanTicket(row pgx.Row) (Ticket, error) {
	var t Ticket
	err := row.Scan(&t.Seq, &t.ID, &t.OrderID, &t.EventID, &t.TicketTypeID, &t.HolderEmail, &t.HolderName,
		&t.Status, &t.PricePaidCents, &t.FeeCents, &t.TaxCents, &t.RefundedCents, &t.CheckedInAt, &t.TransferCount, &t.CreatedAt, &t.Seat)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, errNoRows
	}
	return t, err
}

// CheckIn is a single conditional UPDATE: of two scanners at the same moment, the second
// waits on the row lock, re-reads the row as checked_in and matches nothing (T20).
func (PG) CheckIn(ctx context.Context, q db.Q, orgID, eventID, code string) (Ticket, error) {
	return scanTicket(q.QueryRow(ctx, `UPDATE tickets AS t SET status = 'checked_in', checked_in_at = now()
		WHERE t.code = $3 AND t.org_id = $1 AND t.event_id = $2 AND t.status = 'valid'
		RETURNING `+ticketCols, orgID, eventID, code))
}

func (PG) StatusByCode(ctx context.Context, q db.Q, orgID, eventID, code string) (string, error) {
	var s string
	err := q.QueryRow(ctx, `SELECT status FROM tickets WHERE code = $3 AND org_id = $1 AND event_id = $2`,
		orgID, eventID, code).Scan(&s)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, errNoRows
	}
	return s, err
}

// Attendees walks tickets_event_idx (event_id, seq), so a page costs the same at any depth.
func (PG) Attendees(ctx context.Context, q db.Q, orgID, eventID, pattern string, after int64, limit int) ([]Ticket, error) {
	sql := `SELECT ` + ticketCols + ` FROM tickets t WHERE t.event_id = $2 AND t.org_id = $1 AND t.seq > $3`
	args := []any{orgID, eventID, after, limit}
	if pattern != "" {
		// Safe: only this constant clause is appended; the search text is bound as $5 (escaped by SearchPattern, T4).
		sql += ` AND (t.holder_name ILIKE $5 ESCAPE '\' OR t.holder_email ILIKE $5 ESCAPE '\')`
		args = append(args, pattern)
	}
	rows, err := q.Query(ctx, sql+` ORDER BY t.seq LIMIT $4`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Ticket, error) { return scanTicket(r) })
}
