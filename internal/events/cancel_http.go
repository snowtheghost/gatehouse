package events

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// RegisterCancel mounts POST /api/orgs/{orgId}/events/{eventId}/cancel (piece 8), owner
// only: httpx.Org answers 401, then 404 (not a member, or the event is not this org's),
// then 403 for staff; the service answers 409 event_cancelled. The route takes no body.
func RegisterCancel(mux *http.ServeMux, p *httpx.Pipeline, svc *Cancels) {
	h := handlers{svc.events}
	mux.Handle("POST /api/orgs/{orgId}/events/{eventId}/cancel", httpx.Org(p, httpx.OwnerOnly, h.loadEvent,
		func(c *httpx.Ctx, e Event) error {
			e, err := svc.Cancel(c.Context(), c.OrgID, e.ID)
			if err != nil {
				return err
			}
			return c.JSON(http.StatusOK, map[string]any{"event": e})
		}))
}
