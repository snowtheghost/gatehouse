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
		return t, r.Scan(&t.ID, &t.TicketTypeID, &t.Status, &t.PricePaidCents, &t.FeeCents, &t.TaxCents, &t.Seat)
	})
}

// LockTickets: ORDER BY id under FOR NO KEY UPDATE takes the row locks in id order, so two
// refunds naming the same tickets never deadlock; a check-in or a second refund of a ticket
// waits for this transaction and then sees the ticket void.
func (RefundPG) LockTickets(ctx context.Context, q db.Q, orgID, orderID string, ticketIDs []string) ([]RefundTicket, error) {
	return collectRefundTickets(q.Query(ctx, `SELECT id, ticket_type_id, status, price_cents, fee_cents, tax_cents, seat FROM tickets
		WHERE id = ANY($1) AND order_id = $2 AND org_id = $3 ORDER BY id COLLATE "C" FOR NO KEY UPDATE`,
		ticketIDs, orderID, orgID))
}

func (RefundPG) LockUnvoidedTickets(ctx context.Context, q db.Q, orgID, orderID string) ([]RefundTicket, error) {
	return collectRefundTickets(q.Query(ctx, `SELECT id, ticket_type_id, status, price_cents, fee_cents, tax_cents, seat FROM tickets
		WHERE order_id = $1 AND org_id = $2 AND status <> 'void' ORDER BY id COLLATE "C" FOR NO KEY UPDATE`,
		orderID, orgID))
}

func (RefundPG) InsertRefund(ctx context.Context, q db.Q, orgID string, r Refund) (Refund, error) {
	err := q.QueryRow(ctx, `INSERT INTO refunds (id, org_id, order_id, amount_cents) VALUES ($1, $2, $3, $4)
		RETURNING created_at`, r.ID, orgID, r.OrderID, r.AmountCents).Scan(&r.CreatedAt)
	return r, err
}

// VoidTickets pairs each id with its refunded_cents through unnest of two arrays of the same
// length (both parameters).
func (RefundPG) VoidTickets(ctx context.Context, q db.Q, orgID, orderID, refundID string, ticketIDs []string, refunded []int64) (int, error) {
	tag, err := q.Exec(ctx, `UPDATE tickets t SET status = 'void', voided_at = now(), refund_id = $1, refunded_cents = x.refunded
		FROM unnest($2::text[], $5::bigint[]) AS x(id, refunded)
		WHERE t.id = x.id AND t.order_id = $3 AND t.org_id = $4 AND t.status <> 'void'`, refundID, ticketIDs, orderID, orgID, refunded)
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

// LedgerSums is computed in SQL in one statement (one snapshot): the entries the caller sees
// (ledgerFrom), and the tickets of the events whose entries they see (the same org and lead
// filter, $1 to $3), for D28:
//   - tax_cents: the tax on every ticket that is not void (both kinds of refund return it);
//   - fees_cents: the fee each ticket kept. A ticket that is not void kept its fee. A void
//     ticket kept what it was charged minus what it was paid back: a refund pays back
//     price_paid + tax, so its fee is kept; an event cancel pays back price_paid + fee + tax,
//     so nothing is (payments.RefundFor). Comp tickets cost 0 and add 0.
//
// Every ticket row is a paid ticket: tickets are issued only when their order is paid (or
// as comps, which cost nothing).
func (RefundPG) LedgerSums(ctx context.Context, q db.Q, orgID string, all bool, led []string) (int64, int64, int64, int64, error) {
	var gross, refunded, fees, tax int64
	err := q.QueryRow(ctx, `WITH entries AS (
			SELECT COALESCE(SUM(l.amount_cents) FILTER (WHERE l.type = $4), 0) AS gross,
				COALESCE(SUM(l.amount_cents) FILTER (WHERE l.type = $5), 0) AS refunded`+ledgerFrom+`),
		kept AS (
			SELECT COALESCE(SUM(CASE WHEN t.status = 'void' THEN t.price_cents + t.fee_cents + t.tax_cents - t.refunded_cents
					ELSE t.fee_cents END), 0) AS fees,
				COALESCE(SUM(t.tax_cents) FILTER (WHERE t.status <> 'void'), 0) AS tax
			FROM events e JOIN tickets t ON t.event_id = e.id AND t.org_id = e.org_id
			WHERE e.org_id = $1 AND ($2 OR e.team_id = ANY($3)))
		SELECT entries.gross, entries.refunded, kept.fees, kept.tax FROM entries, kept`,
		orgID, all, led, EntryPayment, EntryRefund).Scan(&gross, &refunded, &fees, &tax)
	return gross, refunded, fees, tax, err
}
