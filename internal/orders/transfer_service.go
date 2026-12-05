package orders

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
	"github.com/snowtheghost/gatehouse/internal/webhooks"
)

// HeldTicket is GET /api/tickets/{ticketId}, and the 404 step of a transfer before its body
// is read: the ticket, code included, if email is its current holder; 404 for anyone else,
// the buyer once it has moved on and the org's owners and staff included (D31, T36).
func (s *Service) HeldTicket(ctx context.Context, email, ticketID string) (Ticket, error) {
	return s.heldTicket(ctx, s.pool, email, ticketID)
}

func (s *Service) heldTicket(ctx context.Context, q db.Q, email, ticketID string) (Ticket, error) {
	if !ids.Plausible(ticketID) {
		return Ticket{}, apperr.NotFoundf("ticket")
	}
	t, err := s.store.TicketHeldBy(ctx, q, email, ticketID)
	if errors.Is(err, errNoRows) {
		return t, apperr.NotFoundf("ticket")
	}
	return t, err
}

// Transfer gives ticketID, held by email, to toEmail and returns it WITHOUT its code: the
// response goes to the person who just gave it away (D34). All in ONE transaction:
//
//  1. find the ticket as its holder's (404 otherwise) to learn its event;
//  2. lock the event row FOR SHARE, then the ticket row FOR UPDATE (the row check-in and
//     refunds lock), in that order only: never a deadlock with creates, refunds (event,
//     then order, then tickets) or an event cancel (event first);
//  3. 404 if the caller no longer holds it (another transfer won), then CheckTransfer:
//     400, then 409 ticket_void, ticket_checked_in, transfer_closed, transfer_limit_reached;
//  4. a new holder (as sent, D32), a NEW code from the issuing generator (the old code is
//     dead at once: check-in finds no ticket with it), transfer_count + 1; id, order,
//     ticket type and price stay;
//  5. ticket.transferred with {ticket, from_email, to_email} and no code (D33, T17).
//
// Whatever races it (check-in, refund, another transfer) waits on the ticket row or makes
// this wait, so exactly one wins and the other sees what the winner did (T30).
func (s *Service) Transfer(ctx context.Context, email, ticketID, toEmail string) (Ticket, error) {
	var out Ticket
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		out = Ticket{} // InTx may run fn again: nothing from a failed run counts
		found, err := s.heldTicket(ctx, tx, email, ticketID)
		if err != nil {
			return err
		}
		ev, err := s.store.ShareTransferEvent(ctx, tx, found.EventID)
		if err != nil {
			return err // never errNoRows: a ticket's event is never deleted
		}
		t, err := s.store.LockTicketHeldBy(ctx, tx, ev.OrgID, found.EventID, ticketID, email)
		if errors.Is(err, errNoRows) {
			return apperr.NotFoundf("ticket") // moved away while we waited: no longer the holder
		}
		if err != nil {
			return err
		}
		if err := CheckTransfer(t, ev, toEmail, clock.Now()); err != nil {
			return err
		}
		moved, err := s.store.MoveTicket(ctx, tx, ev.OrgID, t.ID, toEmail, ids.TicketCode())
		if errors.Is(err, errNoRows) { // never: the row is locked and was just checked
			return fmt.Errorf("transfer %s: ticket changed under its lock", t.ID)
		}
		if err != nil {
			return err
		}
		out = moved.WithoutCode()
		return s.webhooks.Emit(ctx, tx, ev.OrgID, t.EventID, webhooks.TicketTransferred,
			map[string]any{"ticket": out, "from_email": t.HolderEmail, "to_email": toEmail})
	})
	return out, err
}
