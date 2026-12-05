package promos

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

type handlers struct {
	svc    *Service
	events *events.Service
}

// Register mounts the three promo code routes (Addendum B section 1). Each runs through
// httpx.Org (401, then 404 for the org, then the load step: the event through
// EventForCaller, so an event the caller's teams do not cover is 404 (T36), and the code
// through its scoped loader), then the role (owner or staff: every member), then the
// handler decodes the body (400) and calls the service (409). No DELETE route: "Promo codes
// can't be deleted."
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service, ev *events.Service) {
	h := handlers{svc: svc, events: ev}
	mux.Handle("POST /api/orgs/{orgId}/events/{eventId}/promo-codes", httpx.Org(p, httpx.OwnerOrStaff, h.loadEvent, h.create))
	mux.Handle("GET /api/orgs/{orgId}/events/{eventId}/promo-codes", httpx.Org(p, httpx.OwnerOrStaff, h.loadEvent, h.list))
	mux.Handle("PATCH /api/orgs/{orgId}/events/{eventId}/promo-codes/{promoId}", httpx.Org(p, httpx.OwnerOrStaff, h.loadPromo, h.patch))
}

func (h handlers) loadEvent(c *httpx.Ctx) (events.Event, error) {
	return h.events.EventForCaller(c.Context(), c.OrgID, c.Caller.UserID, c.Role, c.PathValue("eventId"))
}

func (h handlers) loadPromo(c *httpx.Ctx) (Promo, error) {
	e, err := h.loadEvent(c)
	if err != nil {
		return Promo{}, err
	}
	return h.svc.PromoInEvent(c.Context(), e, c.PathValue("promoId"))
}

func (h handlers) create(c *httpx.Ctx, e events.Event) error {
	var f Fields
	if err := c.Decode(&f); err != nil {
		return err
	}
	p, err := h.svc.Create(c.Context(), e, f)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, map[string]Promo{"promo_code": p})
}

func (h handlers) list(c *httpx.Ctx, e events.Event) error {
	req, err := c.PageParams()
	if err != nil {
		return err
	}
	rows, err := h.svc.List(c.Context(), e, req.After, req.Fetch())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpx.NewPage(c, req, rows, func(p Promo) int64 { return p.Seq }))
}

func (h handlers) patch(c *httpx.Ctx, p Promo) error {
	var f Patch
	if err := c.Decode(&f); err != nil {
		return err
	}
	out, err := h.svc.Update(c.Context(), p, f)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]Promo{"promo_code": out})
}
