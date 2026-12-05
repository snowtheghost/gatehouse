// Package waitlist is the per-ticket-type waitlist and Release, the only way inventory
// comes back to sale. Piece 1 provides Release; piece 7 adds join, leave and position.
//
// A position is not stored: it is 1 + the number of entries on the same ticket type with
// a smaller seq, so when someone leaves or is promoted everyone behind them moves up.
package waitlist

import (
	"time"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

// CheckJoin is the spec's join rule: "Joining needs a published event that hasn't started
// (otherwise 404 or 409 sales_closed) and a ticket type whose remaining is 0 (otherwise
// 409 not_sold_out)." Checked in that order; joining twice is the store's unique key.
func CheckJoin(e events.Event, tt events.TicketType, now time.Time) error {
	if e.Status != events.Published {
		return apperr.NotFoundf("event")
	}
	if !now.Before(e.StartsAt.Time) {
		return apperr.New(apperr.SalesClosed, "the event has started")
	}
	if tt.Remaining > 0 {
		return apperr.New(apperr.NotSoldOut, "tickets are still on sale")
	}
	return nil
}
