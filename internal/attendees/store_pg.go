package attendees

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// PG is the Postgres Store.
type PG struct{}

func (PG) TicketTypeIDs(ctx context.Context, q db.Q, orgID, eventID string) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT t.id FROM ticket_types t JOIN events e ON e.id = t.event_id
		WHERE e.org_id = $1 AND t.event_id = $2`, orgID, eventID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// InsertComps joins the rows to the org's event and its ticket types, so a ticket can
// only ever be issued inside orgID.
func (PG) InsertComps(ctx context.Context, q db.Q, orgID, eventID string, comps []Comp) error {
	if len(comps) == 0 {
		return nil
	}
	n := len(comps)
	id, code, tt, email, name := make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	for i, c := range comps {
		id[i], code[i], tt[i], email[i], name[i] = c.ID, c.Code, c.TicketTypeID, c.Email, c.Name
	}
	tag, err := q.Exec(ctx, `INSERT INTO tickets (id, code, org_id, event_id, ticket_type_id, holder_email, holder_name, price_cents)
		SELECT x.id, x.code, e.org_id, e.id, t.id, x.email, x.name, 0
		FROM unnest($3::text[], $4::text[], $5::text[], $6::text[], $7::text[]) WITH ORDINALITY AS x(id, code, tt, email, name, n)
		JOIN events e ON e.id = $2 AND e.org_id = $1
		JOIN ticket_types t ON t.id = x.tt AND t.event_id = e.id
		ORDER BY x.n`, orgID, eventID, id, code, tt, email, name)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != int64(n) {
		return fmt.Errorf("issued %d of %d complimentary tickets", tag.RowsAffected(), n)
	}
	return nil
}

func (PG) Attendees(ctx context.Context, q db.Q, orgID, eventID string) ([]Attendee, error) {
	rows, err := q.Query(ctx, `SELECT t.id, t.holder_email, t.holder_name, tt.name, t.seat, t.status, t.checked_in_at
		FROM tickets t JOIN ticket_types tt ON tt.id = t.ticket_type_id
		WHERE t.org_id = $1 AND t.event_id = $2 ORDER BY t.seq`, orgID, eventID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Attendee, error) {
		var a Attendee
		err := r.Scan(&a.TicketID, &a.Email, &a.Name, &a.TicketType, &a.Seat, &a.Status, &a.CheckedInAt)
		return a, err
	})
}
