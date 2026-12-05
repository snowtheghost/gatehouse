package waitlist

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

type handlers struct{ svc *Service }

// Register mounts the waitlist routes. They carry no org in the path and no body: the
// caller acts only on their own entry, and the service loads the event and ticket type
// through their scoped loaders (404).
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service) {
	h := handlers{svc}
	mux.Handle("POST /api/events/{eventId}/ticket-types/{ttId}/waitlist", p.Authed(h.join))
	mux.Handle("DELETE /api/events/{eventId}/ticket-types/{ttId}/waitlist", p.Authed(h.leave))
	mux.Handle("GET /api/events/{eventId}/ticket-types/{ttId}/waitlist/me", p.Authed(h.me))
}

type position struct {
	Position int `json:"position"`
}

func (h handlers) join(c *httpx.Ctx) error {
	pos, err := h.svc.Join(c.Context(), c.Caller.UserID, c.PathValue("eventId"), c.PathValue("ttId"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, position{pos})
}

func (h handlers) leave(c *httpx.Ctx) error {
	if err := h.svc.Leave(c.Context(), c.Caller.UserID, c.PathValue("eventId"), c.PathValue("ttId")); err != nil {
		return err
	}
	return c.NoContent()
}

func (h handlers) me(c *httpx.Ctx) error {
	pos, err := h.svc.Position(c.Context(), c.Caller.UserID, c.PathValue("eventId"), c.PathValue("ttId"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, position{pos})
}
