package webhooks

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

type handlers struct{ svc *Service }

// Register mounts the webhook routes. All four are owner only.
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service) {
	h := handlers{svc}
	mux.Handle("POST /api/orgs/{orgId}/webhooks", httpx.Org(p, httpx.OwnerOnly, httpx.NoLoad, h.create))
	mux.Handle("GET /api/orgs/{orgId}/webhooks", httpx.Org(p, httpx.OwnerOnly, httpx.NoLoad, h.list))
	mux.Handle("DELETE /api/orgs/{orgId}/webhooks/{webhookId}", httpx.Org(p, httpx.OwnerOnly, h.load, h.delete))
	mux.Handle("GET /api/orgs/{orgId}/webhooks/{webhookId}/deliveries", httpx.Org(p, httpx.OwnerOnly, h.load, h.deliveries))
}

func (h handlers) load(c *httpx.Ctx) (Webhook, error) {
	return h.svc.Find(c.Context(), c.OrgID, c.PathValue("webhookId"))
}

func (h handlers) create(c *httpx.Ctx, _ struct{}) error {
	var b struct {
		URL    string   `json:"url"`
		Events []string `json:"events"`
	}
	if err := c.Decode(&b); err != nil {
		return err
	}
	w, secret, err := h.svc.Create(c.Context(), c.OrgID, b.URL, b.Events)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, struct {
		Webhook Webhook `json:"webhook"`
		Secret  string  `json:"secret"`
	}{w, secret})
}

func (h handlers) list(c *httpx.Ctx, _ struct{}) error {
	page, err := c.PageParams()
	if err != nil {
		return err
	}
	rows, err := h.svc.List(c.Context(), c.OrgID, page)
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
