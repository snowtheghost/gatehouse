package orders

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// PG is the Postgres Store.
type PG struct{}

const orderCols = `o.seq, o.id, o.event_id, o.user_id, o.org_id, o.status, o.total_cents, o.expires_at, o.card_last4, o.created_at`

func scanOrder(row pgx.Row, extra ...any) (Order, error) {
	var o Order
	err := row.Scan(append([]any{&o.Seq, &o.ID, &o.EventID, &o.UserID, &o.OrgID, &o.Status, &o.TotalCents,
		&o.ExpiresAt, &o.CardLast4, &o.CreatedAt}, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return o, errNoRows
	}
	return o, err
}

const ticketCols = `t.seq, t.id, t.order_id, t.event_id, t.ticket_type_id, t.holder_email, t.holder_name, t.code,
	t.status, t.price_cents, t.checked_in_at, t.created_at`

func scanTicket(row pgx.Row) (Ticket, error) {
	var t Ticket
	err := row.Scan(&t.Seq, &t.ID, &t.OrderID, &t.EventID, &t.TicketTypeID, &t.HolderEmail, &t.HolderName, &t.Code,
		&t.Status, &t.PriceCents, &t.CheckedInAt, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, errNoRows
	}
	return t, err
}

// OrderInOrg proves the order's event belongs to orgID in the same query (T2).
func (PG) OrderInOrg(ctx context.Context, q db.Q, orgID, orderID string) (Order, error) {
	return scanOrder(q.QueryRow(ctx, `SELECT `+orderCols+` FROM orders o JOIN events e ON e.id = o.event_id
		WHERE e.org_id = $1 AND o.id = $2`, orgID, orderID))
}

// OrderVisibleTo finds the order only if userID is its buyer or a member of its event's org.
func (PG) OrderVisibleTo(ctx context.Context, q db.Q, userID, orderID string) (Order, Access, error) {
	var a Access
	o, err := scanOrder(q.QueryRow(ctx, `SELECT `+orderCols+`, o.user_id = $1, m.user_id IS NOT NULL
		FROM orders o JOIN events e ON e.id = o.event_id
		LEFT JOIN memberships m ON m.org_id = e.org_id AND m.user_id = $1
		WHERE o.id = $2 AND (o.user_id = $1 OR m.user_id IS NOT NULL)`, userID, orderID), &a.Buyer, &a.Member)
	return o, a, err
}

func (PG) Items(ctx context.Context, q db.Q, orderID string) ([]Item, error) {
	rows, err := q.Query(ctx, `SELECT ticket_type_id, quantity, unit_price_cents FROM order_items
		WHERE order_id = $1 ORDER BY seq`, orderID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Item, error) {
		var it Item
		return it, r.Scan(&it.TicketTypeID, &it.Quantity, &it.UnitPriceCents)
	})
}

func (PG) TicketInOrder(ctx context.Context, q db.Q, orderID, ticketID string) (Ticket, error) {
	return scanTicket(q.QueryRow(ctx, `SELECT `+ticketCols+` FROM tickets t WHERE t.order_id = $1 AND t.id = $2`,
		orderID, ticketID))
}

func (PG) InsertOrder(ctx context.Context, q db.Q, o Order, paidAt *time.Time) (Order, error) {
	return scanOrder(q.QueryRow(ctx, `INSERT INTO orders AS o (id, org_id, event_id, user_id, status, total_cents, expires_at, paid_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING `+orderCols,
		o.ID, o.OrgID, o.EventID, o.UserID, o.Status, o.TotalCents, o.ExpiresAt, paidAt))
}

func (PG) InsertItem(ctx context.Context, q db.Q, orderID string, it Item) error {
	_, err := q.Exec(ctx, `INSERT INTO order_items (order_id, ticket_type_id, quantity, unit_price_cents)
		VALUES ($1, $2, $3, $4)`, orderID, it.TicketTypeID, it.Quantity, it.UnitPriceCents)
	return err
}

func (PG) IssueTickets(ctx context.Context, q db.Q, o Order, it Item, codes, ids []string) ([]Ticket, error) {
	rows, err := q.Query(ctx, `INSERT INTO tickets AS t (id, code, org_id, event_id, ticket_type_id, order_id,
			holder_email, holder_name, price_cents)
		SELECT x.id, x.code, $1, $2, $3, $4, u.email, u.name, $6
		FROM unnest($7::text[], $8::text[]) AS x(id, code) JOIN users u ON u.id = $5
		RETURNING `+ticketCols, o.OrgID, o.EventID, it.TicketTypeID, o.ID, o.UserID, it.UnitPriceCents, ids, codes)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Ticket, error) { return scanTicket(r) })
}
