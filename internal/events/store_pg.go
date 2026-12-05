package events

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// PG is the Postgres Store.
type PG struct{}

const eventCols = `e.seq, e.id, e.org_id, e.title, e.description, e.timezone, e.starts_at_local, e.ends_at_local,
	e.starts_at, e.ends_at, e.status,
	CASE WHEN e.cover_mime IS NULL THEN NULL ELSE '/api/events/' || e.id || '/cover' END, e.created_at`

func scanEvent(row pgx.Row) (Event, error) {
	var e Event
	err := row.Scan(&e.Seq, &e.ID, &e.OrgID, &e.Title, &e.Description, &e.Timezone, &e.StartsAtLocal, &e.EndsAtLocal,
		&e.StartsAt, &e.EndsAt, &e.Status, &e.CoverURL, &e.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, errNoRows
	}
	return e, err
}

const ttCols = `t.seq, t.id, t.event_id, e.org_id, t.name, t.price_cents, t.quantity, t.max_per_order,
	t.sales_start, t.sales_end, t.sold, t.held, t.created_at`

func scanTT(row pgx.Row) (TicketType, error) {
	var t TicketType
	err := row.Scan(&t.Seq, &t.ID, &t.EventID, &t.OrgID, &t.Name, &t.PriceCents, &t.Quantity, &t.MaxPerOrder,
		&t.SalesStart, &t.SalesEnd, &t.Sold, &t.Held, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, errNoRows
	}
	t.Remaining = t.Quantity - t.Sold - t.Held
	return t, err
}

func (PG) EventInOrg(ctx context.Context, q db.Q, orgID, eventID string) (Event, error) {
	return scanEvent(q.QueryRow(ctx, `SELECT `+eventCols+` FROM events e WHERE e.org_id = $1 AND e.id = $2`, orgID, eventID))
}

func (PG) TicketTypeInEvent(ctx context.Context, q db.Q, eventID, ttID string) (TicketType, error) {
	return scanTT(q.QueryRow(ctx, `SELECT `+ttCols+` FROM ticket_types t JOIN events e ON e.id = t.event_id
		WHERE t.event_id = $1 AND t.id = $2`, eventID, ttID))
}

// LockTicketTypes locks the rows in ascending id order: Postgres applies FOR UPDATE after
// the sort, so every transaction takes these locks in the same order and none deadlock.
func (PG) LockTicketTypes(ctx context.Context, q db.Q, sortedIDs []string) ([]TicketType, error) {
	rows, err := q.Query(ctx, `SELECT `+ttCols+` FROM ticket_types t JOIN events e ON e.id = t.event_id
		WHERE t.id = ANY($1) ORDER BY t.id COLLATE "C" FOR UPDATE OF t`, sortedIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TicketType
	for rows.Next() {
		t, err := scanTT(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (PG) AddCounters(ctx context.Context, q db.Q, ttID string, dSold, dHeld int) error {
	_, err := q.Exec(ctx, `UPDATE ticket_types SET sold = sold + $2, held = held + $3, updated_at = now() WHERE id = $1`,
		ttID, dSold, dHeld)
	return err
}
