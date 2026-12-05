package events

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// CancelPG is the Postgres CancelStore. Every value in every query is a $n parameter.
type CancelPG struct{}

// LockOrders: FOR UPDATE is applied after the sort, so the order rows are locked in id order.
func (CancelPG) LockOrders(ctx context.Context, q db.Q, orgID, eventID string) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT id FROM orders WHERE org_id = $1 AND event_id = $2
		ORDER BY id COLLATE "C" FOR UPDATE`, orgID, eventID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (CancelPG) CountOrders(ctx context.Context, q db.Q, orgID, eventID string) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM orders WHERE org_id = $1 AND event_id = $2`, orgID, eventID).Scan(&n)
	return n, err
}

// unitsByTicketType reads (ticket_type_id, units) rows.
func unitsByTicketType(rows pgx.Rows, err error) (map[string]int, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var ttID string
		var n int
		if err := rows.Scan(&ttID, &n); err != nil {
			return nil, err
		}
		out[ttID] = n
	}
	return out, rows.Err()
}

// VoidTickets voids checked-in tickets too (spec: "checked-in tickets included").
func (CancelPG) VoidTickets(ctx context.Context, q db.Q, orgID, eventID string) (map[string]int, error) {
	return unitsByTicketType(q.Query(ctx, `WITH v AS (
			UPDATE tickets SET status = 'void', voided_at = now()
			WHERE org_id = $1 AND event_id = $2 AND status <> 'void' RETURNING ticket_type_id)
		SELECT ticket_type_id, count(*) FROM v GROUP BY ticket_type_id`, orgID, eventID))
}

// CancelPendingOrders: the orders are locked (LockOrders), so status = 'pending' is exact.
// An order past its hold that the expiry worker has not reached yet still holds its units;
// it is cancelled here instead, and its units come back once (the worker only takes
// pending orders).
func (CancelPG) CancelPendingOrders(ctx context.Context, q db.Q, orgID, eventID string) (map[string]int, error) {
	return unitsByTicketType(q.Query(ctx, `WITH c AS (
			UPDATE orders SET status = 'cancelled', updated_at = now()
			WHERE org_id = $1 AND event_id = $2 AND status = 'pending' RETURNING id)
		SELECT i.ticket_type_id, sum(i.quantity) FROM order_items i JOIN c ON c.id = i.order_id
		GROUP BY i.ticket_type_id`, orgID, eventID))
}

// FreeSeats runs once every order of the cancelled event is refunded or cancelled: no order
// of it holds a seat any more, so every seat is available again (as its counters say).
func (CancelPG) FreeSeats(ctx context.Context, q db.Q, orgID, eventID string) error {
	_, err := q.Exec(ctx, `UPDATE seats s SET status = 'available', order_id = NULL
		FROM ticket_types t JOIN events e ON e.id = t.event_id
		WHERE s.ticket_type_id = t.id AND t.event_id = $2 AND e.org_id = $1 AND s.status <> 'available'`, orgID, eventID)
	return err
}

func (CancelPG) ClearWaitlist(ctx context.Context, q db.Q, orgID, eventID string) error {
	_, err := q.Exec(ctx, `DELETE FROM waitlist w USING ticket_types t JOIN events e ON e.id = t.event_id
		WHERE w.ticket_type_id = t.id AND t.event_id = $2 AND e.org_id = $1`, orgID, eventID)
	return err
}
