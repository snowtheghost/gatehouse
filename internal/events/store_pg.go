package events

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// PG is the Postgres Store.
type PG struct{}

// eventCols and ttCols are constant column lists concatenated into queries; every value
// in every query goes through a $n parameter.
const eventCols = `e.seq, e.id, e.org_id, e.title, e.description, e.timezone, e.starts_at_local, e.ends_at_local,
	e.starts_at, e.ends_at, e.status,
	CASE WHEN e.cover_mime IS NULL THEN NULL ELSE '/api/events/' || e.id || '/cover' END, e.team_id, e.tax_rate_bps, e.created_at`

func scanEvent(row pgx.Row) (Event, error) {
	var e Event
	err := row.Scan(&e.Seq, &e.ID, &e.OrgID, &e.Title, &e.Description, &e.Timezone, &e.StartsAtLocal, &e.EndsAtLocal,
		&e.StartsAt, &e.EndsAt, &e.Status, &e.CoverURL, &e.TeamID, &e.TaxRateBps, &e.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, errNoRows
	}
	return e, err
}

const ttCols = `t.seq, t.id, t.event_id, e.org_id, t.name, t.price_cents, t.fee_cents, t.quantity, t.max_per_order,
	t.sales_start, t.sales_end, t.sold, t.held, e.tax_rate_bps, t.created_at, t.seated`

func scanTT(row pgx.Row) (TicketType, error) {
	var t TicketType
	err := row.Scan(&t.Seq, &t.ID, &t.EventID, &t.OrgID, &t.Name, &t.PriceCents, &t.FeeCents, &t.Quantity, &t.MaxPerOrder,
		&t.SalesStart, &t.SalesEnd, &t.Sold, &t.Held, &t.TaxRateBps, &t.CreatedAt, &t.Seated)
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
// Only rows of eventID are locked or returned (T2, T20).
func (PG) LockTicketTypes(ctx context.Context, q db.Q, eventID string, sortedIDs []string) ([]TicketType, error) {
	rows, err := q.Query(ctx, `SELECT `+ttCols+` FROM ticket_types t JOIN events e ON e.id = t.event_id
		WHERE t.id = ANY($1) AND t.event_id = $2 ORDER BY t.id COLLATE "C" FOR UPDATE OF t`, sortedIDs, eventID)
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

func scanEvents(rows pgx.Rows, err error) ([]Event, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// InsertEvent inserts e. A team_id that is not a team of e's org, or one deleted since the
// caller checked it, fails the events_team_fkey foreign key (team_id, org_id): errNoTeam.
func (PG) InsertEvent(ctx context.Context, q db.Q, e Event) (Event, error) {
	out, err := scanEvent(q.QueryRow(ctx, `INSERT INTO events AS e
		(id, org_id, title, description, timezone, starts_at_local, ends_at_local, starts_at, ends_at, status, team_id, tax_rate_bps)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING `+eventCols,
		e.ID, e.OrgID, e.Title, e.Description, e.Timezone, e.StartsAtLocal, e.EndsAtLocal, e.StartsAt, e.EndsAt, e.Status, e.TeamID, e.TaxRateBps))
	return out, teamFK(err)
}

// teamFK maps a violation of the events team foreign key to errNoTeam: the team is not
// (or no longer) a team of the event's org. A concurrent team DELETE that won the race
// ends here, never as a 500.
func teamFK(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23503" && pg.ConstraintName == "events_team_fkey" {
		return errNoTeam
	}
	return err
}

// LockEvent takes the event row lock that serialises every change to the event and its
// ticket types. FOR NO KEY UPDATE doesn't block orders' foreign-key checks on the event.
func (PG) LockEvent(ctx context.Context, q db.Q, orgID, eventID string) (Event, error) {
	return scanEvent(q.QueryRow(ctx, `SELECT `+eventCols+` FROM events e WHERE e.org_id = $1 AND e.id = $2
		FOR NO KEY UPDATE`, orgID, eventID))
}

// ShareEvent holds the event row FOR SHARE: it blocks LockEvent's FOR NO KEY UPDATE (a team
// move, a cancel) until the transaction ends. FOR KEY SHARE would not: it is compatible with
// FOR NO KEY UPDATE. Other FOR SHARE holders (orders being created) and foreign-key checks
// on the event are not blocked.
func (PG) ShareEvent(ctx context.Context, q db.Q, orgID, eventID string) (Event, error) {
	return scanEvent(q.QueryRow(ctx, `SELECT `+eventCols+` FROM events e WHERE e.org_id = $1 AND e.id = $2
		FOR SHARE`, orgID, eventID))
}

// UpdateEvent writes e's fields, its team included (errNoTeam as in InsertEvent).
func (PG) UpdateEvent(ctx context.Context, q db.Q, orgID string, e Event) (Event, error) {
	out, err := scanEvent(q.QueryRow(ctx, `UPDATE events AS e SET title = $3, description = $4, timezone = $5,
		starts_at_local = $6, ends_at_local = $7, starts_at = $8, ends_at = $9, status = $10, team_id = $11,
		tax_rate_bps = $12, updated_at = now()
		WHERE e.org_id = $1 AND e.id = $2 RETURNING `+eventCols,
		orgID, e.ID, e.Title, e.Description, e.Timezone, e.StartsAtLocal, e.EndsAtLocal, e.StartsAt, e.EndsAt, e.Status, e.TeamID, e.TaxRateBps))
	return out, teamFK(err)
}

// OrgEvents filters by the caller's teams.Scope in SQL, so pages are full and never leak:
// all is Scope.All() (owner, or staff in no team), covered is Scope.CoveredIDs(), both
// passed as parameters.
func (PG) OrgEvents(ctx context.Context, q db.Q, orgID string, all bool, covered []string, after int64, limit int) ([]Event, error) {
	return scanEvents(q.Query(ctx, `SELECT `+eventCols+` FROM events e WHERE e.org_id = $1 AND e.seq > $2
		AND ($4 OR e.team_id IS NULL OR e.team_id = ANY($5))
		ORDER BY e.seq LIMIT $3`, orgID, after, limit, all, covered))
}

func (PG) PublishedEvents(ctx context.Context, q db.Q, orgSlug *string, after int64, limit int) ([]Event, error) {
	if orgSlug == nil {
		return scanEvents(q.Query(ctx, `SELECT `+eventCols+` FROM events e WHERE e.status = 'published' AND e.seq > $1
			ORDER BY e.seq LIMIT $2`, after, limit))
	}
	return scanEvents(q.Query(ctx, `SELECT `+eventCols+` FROM events e JOIN orgs o ON o.id = e.org_id
		WHERE o.slug = $1 AND e.status = 'published' AND e.seq > $2 ORDER BY e.seq LIMIT $3`, *orgSlug, after, limit))
}

func (PG) PublishedEvent(ctx context.Context, q db.Q, eventID string) (Event, error) {
	return scanEvent(q.QueryRow(ctx, `SELECT `+eventCols+` FROM events e WHERE e.id = $1 AND e.status = 'published'`, eventID))
}

func (PG) HasTicketTypes(ctx context.Context, q db.Q, eventID string) (bool, error) {
	var has bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ticket_types WHERE event_id = $1)`, eventID).Scan(&has)
	return has, err
}

func (PG) TicketTypesOf(ctx context.Context, q db.Q, eventIDs []string) ([]TicketType, error) {
	rows, err := q.Query(ctx, `SELECT `+ttCols+` FROM ticket_types t JOIN events e ON e.id = t.event_id
		WHERE t.event_id = ANY($1) ORDER BY t.seq`, eventIDs)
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

// InsertTicketType inserts t under its event only if that event belongs to orgID.
func (PG) InsertTicketType(ctx context.Context, q db.Q, orgID string, t TicketType) (TicketType, error) {
	err := q.QueryRow(ctx, `INSERT INTO ticket_types
		(id, event_id, name, price_cents, quantity, max_per_order, sales_start, sales_end, fee_cents, seated)
		SELECT $1, e.id, $4, $5, $6, $7, $8, $9, $10, $11 FROM events e WHERE e.id = $2 AND e.org_id = $3
		RETURNING seq, created_at`,
		t.ID, t.EventID, orgID, t.Name, t.PriceCents, t.Quantity, t.MaxPerOrder, t.SalesStart, t.SalesEnd, t.FeeCents, t.Seated).Scan(&t.Seq, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, errNoRows
	}
	t.OrgID = orgID
	return t, err
}

func (PG) UpdateTicketType(ctx context.Context, q db.Q, orgID string, t TicketType) (TicketType, error) {
	return scanTT(q.QueryRow(ctx, `UPDATE ticket_types AS t SET name = $3, price_cents = $4, quantity = $5,
		max_per_order = $6, sales_start = $7, sales_end = $8, fee_cents = $9, updated_at = now()
		FROM events e WHERE e.id = t.event_id AND e.org_id = $1 AND t.id = $2 RETURNING `+ttCols,
		orgID, t.ID, t.Name, t.PriceCents, t.Quantity, t.MaxPerOrder, t.SalesStart, t.SalesEnd, t.FeeCents))
}
