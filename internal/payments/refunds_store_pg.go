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

// LockMemberRole: T1's team member add and remove lock this same row FOR UPDATE first
// (teams.Service.lockForMembers), and the org's role change and member removal update or
// delete it, so while a refund holds it FOR SHARE the caller's role and teams cannot change
// until the refund commits: its lead check and its order.refunded emit see the same teams.
func (RefundPG) LockMemberRole(ctx context.Context, q db.Q, orgID, userID string) (string, bool, error) {
	var role string
	err := q.QueryRow(ctx, `SELECT role FROM memberships WHERE org_id = $1 AND user_id = $2 FOR SHARE`,
		orgID, userID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return role, err == nil, err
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

// ledgerFrom is the ledger rows one caller sees: the org's, joined to each entry's order and
// event, and for a lead ($2 false) only events whose team is in the led set $3: teams.Scope's
// led rule (an event with no team is led by no one but an owner). A constant fragment shared
// by the page and its summary so they always cover the same entries; values are parameters.
const ledgerFrom = ` FROM ledger l JOIN orders o ON o.id = l.order_id AND o.org_id = l.org_id
	JOIN events e ON e.id = o.event_id AND e.org_id = o.org_id
	WHERE l.org_id = $1 AND ($2 OR e.team_id = ANY($3))`

// LedgerPage uses the (org_id, seq) index.
func (RefundPG) LedgerPage(ctx context.Context, q db.Q, orgID string, all bool, led []string, after int64, limit int) ([]LedgerEntry, error) {
	rows, err := q.Query(ctx, `SELECT l.seq, l.id, l.org_id, l.order_id, l.type, l.amount_cents, l.created_at`+ledgerFrom+`
		AND l.seq > $4 ORDER BY l.seq LIMIT $5`, orgID, all, led, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (LedgerEntry, error) {
		var e LedgerEntry
		return e, r.Scan(&e.Seq, &e.ID, &e.OrgID, &e.OrderID, &e.Type, &e.AmountCents, &e.CreatedAt)
	})
}

// LedgerSums is computed in SQL over every entry the caller sees in one statement (one snapshot).
func (RefundPG) LedgerSums(ctx context.Context, q db.Q, orgID string, all bool, led []string) (int64, int64, error) {
	var gross, refunded int64
	err := q.QueryRow(ctx, `SELECT COALESCE(SUM(l.amount_cents) FILTER (WHERE l.type = $4), 0),
		COALESCE(SUM(l.amount_cents) FILTER (WHERE l.type = $5), 0)`+ledgerFrom,
		orgID, all, led, EntryPayment, EntryRefund).Scan(&gross, &refunded)
	return gross, refunded, err
}
