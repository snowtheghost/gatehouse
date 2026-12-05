package payments

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// RefundPG is the Postgres RefundStore. Every value in every query is a $n parameter.
type RefundPG struct{}

func (RefundPG) LockOrderStatus(ctx context.Context, q db.Q, orgID, orderID string) (string, bool, error) {
	var status string
	err := q.QueryRow(ctx, `SELECT status FROM orders WHERE id = $1 AND org_id = $2 FOR NO KEY UPDATE`,
		orderID, orgID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return status, err == nil, err
}

func collectRefundTickets(rows pgx.Rows, err error) ([]RefundTicket, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (RefundTicket, error) {
		var t RefundTicket
		return t, r.Scan(&t.ID, &t.TicketTypeID, &t.Status, &t.PriceCents)
	})
}

// LockTickets: ORDER BY id under FOR NO KEY UPDATE takes the row locks in id order, so two
// refunds naming the same tickets never deadlock; a check-in or a second refund of a ticket
// waits for this transaction and then sees the ticket void.
func (RefundPG) LockTickets(ctx context.Context, q db.Q, orgID, orderID string, ticketIDs []string) ([]RefundTicket, error) {
	return collectRefundTickets(q.Query(ctx, `SELECT id, ticket_type_id, status, price_cents FROM tickets
		WHERE id = ANY($1) AND order_id = $2 AND org_id = $3 ORDER BY id COLLATE "C" FOR NO KEY UPDATE`,
		ticketIDs, orderID, orgID))
}

func (RefundPG) LockUnvoidedTickets(ctx context.Context, q db.Q, orgID, orderID string) ([]RefundTicket, error) {
	return collectRefundTickets(q.Query(ctx, `SELECT id, ticket_type_id, status, price_cents FROM tickets
		WHERE order_id = $1 AND org_id = $2 AND status <> 'void' ORDER BY id COLLATE "C" FOR NO KEY UPDATE`,
		orderID, orgID))
}

func (RefundPG) InsertRefund(ctx context.Context, q db.Q, orgID string, r Refund) (Refund, error) {
	err := q.QueryRow(ctx, `INSERT INTO refunds (id, org_id, order_id, amount_cents) VALUES ($1, $2, $3, $4)
		RETURNING created_at`, r.ID, orgID, r.OrderID, r.AmountCents).Scan(&r.CreatedAt)
	return r, err
}

func (RefundPG) VoidTickets(ctx context.Context, q db.Q, orgID, orderID, refundID string, ticketIDs []string) (int, error) {
	tag, err := q.Exec(ctx, `UPDATE tickets SET status = 'void', voided_at = now(), refund_id = $1
		WHERE id = ANY($2) AND order_id = $3 AND org_id = $4 AND status <> 'void'`, refundID, ticketIDs, orderID, orgID)
	return int(tag.RowsAffected()), err
}

func (RefundPG) CountUnvoidedTickets(ctx context.Context, q db.Q, orgID, orderID string) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM tickets WHERE order_id = $1 AND org_id = $2 AND status <> 'void'`,
		orderID, orgID).Scan(&n)
	return n, err
}

func (RefundPG) SetOrderStatus(ctx context.Context, q db.Q, orgID, orderID, status string) error {
	_, err := q.Exec(ctx, `UPDATE orders SET status = $1, updated_at = now() WHERE id = $2 AND org_id = $3`,
		status, orderID, orgID)
	return err
}

// InsertRefundEntry only ever INSERTs: a refund adds a row and never edits a payment (T3).
func (RefundPG) InsertRefundEntry(ctx context.Context, q db.Q, orgID, entryID string, r Refund) error {
	_, err := q.Exec(ctx, `INSERT INTO ledger (id, org_id, order_id, refund_id, type, amount_cents)
		VALUES ($1, $2, $3, $4, 'refund', $5)`, entryID, orgID, r.OrderID, r.ID, r.AmountCents)
	return err
}

// LedgerPage uses the (org_id, seq) index.
func (RefundPG) LedgerPage(ctx context.Context, q db.Q, orgID string, after int64, limit int) ([]LedgerEntry, error) {
	rows, err := q.Query(ctx, `SELECT seq, id, order_id, type, amount_cents, created_at FROM ledger
		WHERE org_id = $1 AND seq > $2 ORDER BY seq LIMIT $3`, orgID, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (LedgerEntry, error) {
		var e LedgerEntry
		return e, r.Scan(&e.Seq, &e.ID, &e.OrderID, &e.Type, &e.AmountCents, &e.CreatedAt)
	})
}

// LedgerSums is computed in SQL over the whole org in one statement (one snapshot).
func (RefundPG) LedgerSums(ctx context.Context, q db.Q, orgID string) (int64, int64, error) {
	var gross, refunded int64
	err := q.QueryRow(ctx, `SELECT COALESCE(SUM(amount_cents) FILTER (WHERE type = 'payment'), 0),
		COALESCE(SUM(amount_cents) FILTER (WHERE type = 'refund'), 0) FROM ledger WHERE org_id = $1`,
		orgID).Scan(&gross, &refunded)
	return gross, refunded, err
}
