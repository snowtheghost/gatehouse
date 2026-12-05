package orders

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// The Postgres side of transfers (Addendum B). Every value is a $n parameter; ticketCols is
// a constant column list.

// TicketHeldBy is the scoped loader behind both ticket routes: the row is found only when
// $2 is its holder, so anyone else (owners and staff included, D31) gets errNoRows.
func (PG) TicketHeldBy(ctx context.Context, q db.Q, email, ticketID string) (Ticket, error) {
	return scanTicket(q.QueryRow(ctx, `SELECT `+ticketCols+` FROM tickets t
		WHERE t.id = $1 AND lower(t.holder_email) = lower($2)`, ticketID, email))
}

// ShareTransferEvent takes the event row FOR SHARE, the first lock of a transfer (the same
// lock order creates take): an event cancel or PATCH waits for the transfer, or the
// transfer waits for it and then sees its new status and start. No org id to filter by:
// eventID is never a path value, only the event_id of a ticket TicketHeldBy just found for
// its holder, and the org id read here then scopes every later query of the transfer.
func (PG) ShareTransferEvent(ctx context.Context, q db.Q, eventID string) (TransferEvent, error) {
	var e TransferEvent
	err := q.QueryRow(ctx, `SELECT org_id, status, starts_at FROM events WHERE id = $1 FOR SHARE`,
		eventID).Scan(&e.OrgID, &e.Status, &e.StartsAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, errNoRows
	}
	return e, err
}

// LockTicketHeldBy takes the ticket row FOR UPDATE, the row check-in and refunds also lock.
// A transfer, check-in or refund already holding it makes this wait; Postgres then checks
// the WHERE again on the row as committed, so if another transfer moved the ticket away,
// nothing matches and the caller gets 404 ("its caller is no longer the holder").
func (PG) LockTicketHeldBy(ctx context.Context, q db.Q, orgID, eventID, ticketID, email string) (Ticket, error) {
	return scanTicket(q.QueryRow(ctx, `SELECT `+ticketCols+` FROM tickets t
		WHERE t.id = $1 AND t.org_id = $2 AND t.event_id = $3 AND lower(t.holder_email) = lower($4)
		FOR UPDATE`, ticketID, orgID, eventID, email))
}

// MoveTicket is conditional on the state the caller just checked under the lock (valid,
// under the limit), so it can never move a void, checked-in or used-up ticket. holder_name
// becomes the name on the recipient's account (users are global, not per org, and one per
// email without case: users_email_lower_key), or blank when they have none. The previous
// holder's name never stays.
func (PG) MoveTicket(ctx context.Context, q db.Q, orgID, ticketID, toEmail, code string) (Ticket, error) {
	return scanTicket(q.QueryRow(ctx, `UPDATE tickets AS t
		SET holder_email = $3, code = $4, transfer_count = t.transfer_count + 1,
			holder_name = COALESCE((SELECT u.name FROM users u WHERE lower(u.email) = lower($3)), '')
		WHERE t.id = $1 AND t.org_id = $2 AND t.status = 'valid' AND t.transfer_count < $5
		RETURNING `+ticketCols, ticketID, orgID, toEmail, code, MaxTransfers))
}

// TicketsOf reads the tickets of a page of orders in one query (no N+1).
func (PG) TicketsOf(ctx context.Context, q db.Q, orderIDs []string) (map[string][]Ticket, error) {
	ts, err := collectTickets(q.Query(ctx, `SELECT `+ticketCols+` FROM tickets t WHERE t.order_id = ANY($1)
		ORDER BY t.seq`, orderIDs))
	if err != nil {
		return nil, err
	}
	out := map[string][]Ticket{}
	for _, t := range ts {
		out[*t.OrderID] = append(out[*t.OrderID], t)
	}
	return out, nil
}
