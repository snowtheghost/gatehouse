package waitlist

import (
	"errors"
	"testing"
	"time"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
)

func code(err error) string {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

// "Joining needs a published event that hasn't started (otherwise 404 or 409 sales_closed)
// and a ticket type whose remaining is 0 (otherwise 409 not_sold_out)."
func TestCheckJoin(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	future, past := clock.T(now.Add(time.Hour)), clock.T(now.Add(-time.Hour))
	for _, c := range []struct {
		name      string
		status    string
		starts    clock.Time
		remaining int
		want      string
	}{
		{"published, not started, sold out", events.Published, future, 0, ""},
		{"draft", events.Draft, future, 0, apperr.NotFound},
		{"cancelled", events.Cancelled, future, 0, apperr.NotFound},
		{"draft beats started and on sale", events.Draft, past, 3, apperr.NotFound},
		{"started", events.Published, past, 0, apperr.SalesClosed},
		{"starting this instant", events.Published, clock.T(now), 0, apperr.SalesClosed},
		{"started beats on sale", events.Published, past, 3, apperr.SalesClosed},
		{"on sale", events.Published, future, 1, apperr.NotSoldOut},
	} {
		err := CheckJoin(events.Event{Status: c.status, StartsAt: c.starts}, events.TicketType{Remaining: c.remaining}, now)
		if code(err) != c.want || (c.want == "" && err != nil) {
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		}
	}
}
