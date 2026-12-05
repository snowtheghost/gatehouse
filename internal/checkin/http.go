package checkin

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// checkedIn is the check-in response's ticket: the Ticket plus its code, which is the code
// the caller just sent (it matched exactly), so echoing it leaks nothing.
type checkedIn struct {
	Ticket
	Code string `json:"code"`
}

// Register mounts the check-in and attendee list routes (owner and staff).
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service) {
	event := func(c *httpx.Ctx) (events.Event, error) {
		return svc.Event(c.Context(), c.OrgID, c.Caller.UserID, c.Role, c.PathValue("eventId"))
	}

	mux.Handle("POST /api/orgs/{orgId}/events/{eventId}/check-in", httpx.Org(p, httpx.OwnerOrStaff, event,
		func(c *httpx.Ctx, e events.Event) error {
			var body struct {
				Code string `json:"code"`
			}
			if err := c.Decode(&body); err != nil {
				return err
			}
			t, err := svc.CheckIn(c.Context(), c.OrgID, e.ID, body.Code)
			if err != nil {
				return err
			}
			return c.JSON(http.StatusOK, map[string]checkedIn{"ticket": {Ticket: t, Code: body.Code}})
		}))

	mux.Handle("GET /api/orgs/{orgId}/events/{eventId}/attendees", httpx.Org(p, httpx.OwnerOrStaff, event,
		func(c *httpx.Ctx, e events.Event) error {
			req, err := c.PageParams()
			if err != nil {
				return err
			}
			rows, err := svc.Attendees(c.Context(), c.OrgID, e.ID, c.R.URL.Query().Get("q"), req.After, req.Fetch())
			if err != nil {
				return err
			}
			return c.JSON(http.StatusOK, httpx.NewPage(c, req, rows, func(t Ticket) int64 { return t.Seq }))
		}))
}
