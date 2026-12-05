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

// orderCols and ticketCols are constant column lists concatenated into queries; every value
// in every query goes through a $n parameter.
const orderCols = `o.seq, o.id, o.event_id, o.user_id, o.org_id, o.status, o.subtotal_cents, o.discount_cents,
	o.fees_cents, o.tax_cents, o.total_cents, o.expires_at, o.card_last4, o.created_at`

func scanOrder(row pgx.Row, extra ...any) (Order, error) {
	var o Order
	err := row.Scan(append([]any{&o.Seq, &o.ID, &o.EventID, &o.UserID, &o.OrgID, &o.Status, &o.SubtotalCents, &o.DiscountCents,
		&o.FeesCents, &o.TaxCents, &o.TotalCents, &o.ExpiresAt, &o.CardLast4, &o.CreatedAt}, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return o, errNoRows
	}
	return o, err
}

const ticketCols = `t.seq, t.id, t.order_id, t.event_id, t.ticket_type_id, t.holder_email, t.holder_name, t.code,
	t.status, t.price_cents, t.fee_cents, t.tax_cents, t.refunded_cents, t.checked_in_at, t.transfer_count, t.created_at, t.seat`

func scanTicket(row pgx.Row) (Ticket, error) {
	var t Ticket
	err := row.Scan(&t.Seq, &t.ID, &t.OrderID, &t.EventID, &t.TicketTypeID, &t.HolderEmail, &t.HolderName, &t.Code,
		&t.Status, &t.PricePaidCents, &t.FeeCents, &t.TaxCents, &t.RefundedCents, &t.CheckedInAt, &t.TransferCount, &t.CreatedAt, &t.Seat)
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

// OrderVisibleTo finds the order only if userID is its buyer or a member of its event's org,
// with the member's role and the event's team, so the service can apply the team scope.
func (PG) OrderVisibleTo(ctx context.Context, q db.Q, userID, orderID string) (Order, Access, error) {
	var a Access
	o, err := scanOrder(q.QueryRow(ctx, `SELECT `+orderCols+`, o.user_id = $1, m.user_id IS NOT NULL, coalesce(m.role, ''), e.team_id
		FROM orders o JOIN events e ON e.id = o.event_id
		LEFT JOIN memberships m ON m.org_id = e.org_id AND m.user_id = $1
		WHERE o.id = $2 AND (o.user_id = $1 OR m.user_id IS NOT NULL)`, userID, orderID), &a.Buyer, &a.Member, &a.Role, &a.TeamID)
	return o, a, err
}

// itemCols is a constant column list concatenated into queries.
// seats is NULL for an unseated line and scans to a nil slice.
const itemCols = `ticket_type_id, quantity, unit_price_cents, unit_price_paid_cents, unit_fee_cents, unit_tax_cents, seats`

func scanItem(row pgx.Row, extra ...any) (Item, error) {
	var it Item
	err := row.Scan(append(extra, &it.TicketTypeID, &it.Quantity, &it.UnitPriceCents, &it.UnitPricePaidCents,
		&it.UnitFeeCents, &it.UnitTaxCents, &it.Seats)...)
	return it, err
}

func (PG) Items(ctx context.Context, q db.Q, orderID string) ([]Item, error) {
	rows, err := q.Query(ctx, `SELECT `+itemCols+` FROM order_items WHERE order_id = $1 ORDER BY seq`, orderID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Item, error) { return scanItem(r) })
}

func (PG) TicketInOrder(ctx context.Context, q db.Q, orderID, ticketID string) (Ticket, error) {
	return scanTicket(q.QueryRow(ctx, `SELECT `+ticketCols+` FROM tickets t WHERE t.order_id = $1 AND t.id = $2`,
		orderID, ticketID))
}

func (PG) InsertOrder(ctx context.Context, q db.Q, o Order, paidAt *time.Time) (Order, error) {
	return scanOrder(q.QueryRow(ctx, `INSERT INTO orders AS o (id, org_id, event_id, user_id, status, subtotal_cents,
			discount_cents, fees_cents, tax_cents, total_cents, expires_at, paid_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING `+orderCols,
		o.ID, o.OrgID, o.EventID, o.UserID, o.Status, o.SubtotalCents, o.DiscountCents, o.FeesCents, o.TaxCents, o.TotalCents,
		o.ExpiresAt, paidAt))
}

// InsertItem stores the line with its seats (D37); pgx sends a nil slice as NULL, so an
// unseated line stores none.
func (PG) InsertItem(ctx context.Context, q db.Q, orderID string, it Item) error {
	_, err := q.Exec(ctx, `INSERT INTO order_items (order_id, `+itemCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		orderID, it.TicketTypeID, it.Quantity, it.UnitPriceCents, it.UnitPricePaidCents, it.UnitFeeCents, it.UnitTaxCents, it.Seats)
	return err
}

// IssueTickets copies the line's captured prices onto each ticket (Addendum B: priced when
// the order was created, never changed afterwards), with seats[i] as ticket i's seat. unnest
// with several arrays pads a shorter one with NULLs (Postgres docs), so an unseated line
// passes no seats and every seat is NULL.
func (PG) IssueTickets(ctx context.Context, q db.Q, o Order, it Item, codes, ids, seats []string) ([]Ticket, error) {
	if seats == nil {
		seats = []string{}
	}
	rows, err := q.Query(ctx, `INSERT INTO tickets AS t (id, code, org_id, event_id, ticket_type_id, order_id,
			holder_email, holder_name, price_cents, fee_cents, tax_cents, seat)
		SELECT x.id, x.code, $1, $2, $3, $4, u.email, u.name, $6, $9, $10, x.seat
		FROM unnest($7::text[], $8::text[], $11::text[]) AS x(id, code, seat) JOIN users u ON u.id = $5
		RETURNING `+ticketCols, o.OrgID, o.EventID, it.TicketTypeID, o.ID, o.UserID, it.UnitPricePaidCents, ids, codes,
		it.UnitFeeCents, it.UnitTaxCents, seats)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Ticket, error) { return scanTicket(r) })
}

// CommitAsync: SET LOCAL ends with the transaction, so nothing else on this connection
// skips the disk wait.
func (PG) CommitAsync(ctx context.Context, q db.Q) error {
	_, err := q.Exec(ctx, `SET LOCAL synchronous_commit = off`)
	return err
}

// LockPublishedEvent takes the event row FOR SHARE: concurrent orders share it, but a
// change to the event (piece 3's FOR NO KEY UPDATE, the cancel's UPDATE) waits for orders
// in flight, and an order waits for such a change and then sees the new status. It is
// always taken before the ticket type locks, the same order as every event change.
func (PG) LockPublishedEvent(ctx context.Context, q db.Q, eventID string) (EventRef, error) {
	var e EventRef
	err := q.QueryRow(ctx, `SELECT id, org_id, starts_at, tax_rate_bps FROM events WHERE id = $1 AND status = 'published' FOR SHARE`,
		eventID).Scan(&e.ID, &e.OrgID, &e.StartsAt, &e.TaxRateBps)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, errNoRows
	}
	return e, err
}

// MarkPaid and MarkCancelled are the conditional UPDATEs that make paying and cancelling
// happen at most once per order (T20): the row lock queues concurrent attempts, and each
// one after the first sees a status that is no longer pending and changes nothing.
// expires_at > now() refuses an order whose hold has ended even before the expiry worker
// has marked it expired. user_id = $2 scopes the write to the buyer.
func (PG) MarkPaid(ctx context.Context, q db.Q, buyerID, orderID, cardLast4 string) (Order, error) {
	return scanOrder(q.QueryRow(ctx, `UPDATE orders AS o SET status = 'paid', card_last4 = $3, paid_at = now(), updated_at = now()
		WHERE o.id = $1 AND o.user_id = $2 AND o.status = 'pending' AND o.expires_at > now()
		RETURNING `+orderCols, orderID, buyerID, cardLast4))
}

func (PG) MarkCancelled(ctx context.Context, q db.Q, buyerID, orderID string) (Order, error) {
	return scanOrder(q.QueryRow(ctx, `UPDATE orders AS o SET status = 'cancelled', updated_at = now()
		WHERE o.id = $1 AND o.user_id = $2 AND o.status = 'pending' AND o.expires_at > now()
		RETURNING `+orderCols, orderID, buyerID))
}

// ClaimExpired: FOR UPDATE SKIP LOCKED lets several workers (or app instances) run at
// once without waiting on each other or on an order being paid or cancelled right now;
// the outer status check makes the move pending -> expired happen at most once.
func (PG) ClaimExpired(ctx context.Context, q db.Q) (Order, error) {
	return scanOrder(q.QueryRow(ctx, `UPDATE orders AS o SET status = 'expired', updated_at = now()
		WHERE o.id = (SELECT id FROM orders WHERE status = 'pending' AND expires_at <= now()
			ORDER BY expires_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		AND o.status = 'pending'
		RETURNING `+orderCols))
}

func collectTickets(rows pgx.Rows, err error) ([]Ticket, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Ticket, error) { return scanTicket(r) })
}

func collectOrders(rows pgx.Rows, err error) ([]Order, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Order, error) { return scanOrder(r) })
}

func (PG) Tickets(ctx context.Context, q db.Q, orderID string) ([]Ticket, error) {
	return collectTickets(q.Query(ctx, `SELECT `+ticketCols+` FROM tickets t WHERE t.order_id = $1 ORDER BY t.seq`, orderID))
}

func (PG) ItemsOf(ctx context.Context, q db.Q, orderIDs []string) (map[string][]Item, error) {
	rows, err := q.Query(ctx, `SELECT order_id, `+itemCols+` FROM order_items WHERE order_id = ANY($1) ORDER BY seq`, orderIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Item{}
	for rows.Next() {
		var orderID string
		it, err := scanItem(rows, &orderID)
		if err != nil {
			return nil, err
		}
		out[orderID] = append(out[orderID], it)
	}
	return out, rows.Err()
}

func (PG) BuyerOrders(ctx context.Context, q db.Q, userID string, after int64, limit int) ([]Order, error) {
	return collectOrders(q.Query(ctx, `SELECT `+orderCols+` FROM orders o WHERE o.user_id = $1 AND o.seq > $2
		ORDER BY o.seq LIMIT $3`, userID, after, limit))
}

// OrgOrders uses orders.org_id (the event's org, copied at creation) and the (org_id, seq)
// index. The team filter is teams.Scope's covered rule, as parameters: $2 is All(), $3 the
// covered team ids; in SQL, so every page is full and no hidden order is ever read.
func (PG) OrgOrders(ctx context.Context, q db.Q, orgID string, all bool, covered []string, after int64, limit int) ([]Order, error) {
	return collectOrders(q.Query(ctx, `SELECT `+orderCols+` FROM orders o JOIN events e ON e.id = o.event_id AND e.org_id = o.org_id
		WHERE o.org_id = $1 AND ($2 OR e.team_id IS NULL OR e.team_id = ANY($3)) AND o.seq > $4
		ORDER BY o.seq LIMIT $5`, orgID, all, covered, after, limit))
}

// HolderTickets matches holder_email case-insensitively (the (lower(holder_email), seq)
// index). Tickets only: complimentary tickets have no order, so no join to orders.
func (PG) HolderTickets(ctx context.Context, q db.Q, email string, after int64, limit int) ([]Ticket, error) {
	return collectTickets(q.Query(ctx, `SELECT `+ticketCols+` FROM tickets t WHERE lower(t.holder_email) = lower($1)
		AND t.seq > $2 ORDER BY t.seq LIMIT $3`, email, after, limit))
}
