package webhooks

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

type handlers struct{ svc *Service }

// Register mounts the webhook routes. All four admit owners and staff; who may act is then
// decided by Manager in the load step (Addendum A: an owner all, a lead their own, other
// staff 403), still before the body or the query is read.
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service) {
	h := handlers{svc}
	mux.Handle("POST /api/orgs/{orgId}/webhooks", httpx.Org(p, httpx.OwnerOrStaff, h.manager, h.create))
	mux.Handle("GET /api/orgs/{orgId}/webhooks", httpx.Org(p, httpx.OwnerOrStaff, h.manager, h.list))
	mux.Handle("DELETE /api/orgs/{orgId}/webhooks/{webhookId}", httpx.Org(p, httpx.OwnerOrStaff, h.load, h.delete))
	mux.Handle("GET /api/orgs/{orgId}/webhooks/{webhookId}/deliveries", httpx.Org(p, httpx.OwnerOrStaff, h.load, h.deliveries))
}

func (h handlers) manager(c *httpx.Ctx) (Manager, error) {
	return h.svc.Manager(c.Context(), c.OrgID, c.Caller.UserID, c.Role)
}

func (h handlers) load(c *httpx.Ctx) (Webhook, error) {
	return h.svc.Find(c.Context(), c.OrgID, c.PathValue("webhookId"), c.Caller.UserID, c.Role)
}

func (h handlers) create(c *httpx.Ctx, m Manager) error {
	var b struct {
		URL    string   `json:"url"`
		Events []string `json:"events"`
	}
	if err := c.Decode(&b); err != nil {
		return err
	}
	w, secret, err := h.svc.Create(c.Context(), c.OrgID, m, b.URL, b.Events)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, struct {
		Webhook Webhook `json:"webhook"`
		Secret  string  `json:"secret"`
	}{w, secret})
}

func (h handlers) list(c *httpx.Ctx, m Manager) error {
	page, err := c.PageParams()
	if err != nil {
		return err
	}
	rows, err := h.svc.List(c.Context(), c.OrgID, m, page)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpx.NewPage(c, page, rows, func(w Webhook) int64 { return w.Seq }))
}

func (h handlers) delete(c *httpx.Ctx, w Webhook) error {
	if err := h.svc.Delete(c.Context(), c.OrgID, w.ID); err != nil {
		return err
	}
	return c.NoContent()
}

func (h handlers) deliveries(c *httpx.Ctx, w Webhook) error {
	page, err := c.PageParams()
	if err != nil {
		return err
	}
	rows, err := h.svc.Deliveries(c.Context(), c.OrgID, w.ID, page)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpx.NewPage(c, page, rows, func(d Delivery) int64 { return d.Seq }))
}
