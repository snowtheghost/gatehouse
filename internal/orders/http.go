package orders

import (
	"encoding/json"
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
	"github.com/snowtheghost/gatehouse/internal/platform/idem"
)

type handlers struct{ svc *Service }

// Register mounts the order routes of piece 4 (create and reads). Pay and cancel are
// piece 5's.
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service) {
	h := handlers{svc: svc}
	mux.Handle("POST /api/events/{eventId}/orders", p.Authed(h.create))
	mux.Handle("GET /api/orders/{orderId}", p.Authed(h.get))
	mux.Handle("GET /api/me/orders", p.Authed(h.myOrders))
	mux.Handle("GET /api/me/tickets", p.Authed(h.myTickets))
	mux.Handle("GET /api/orgs/{orgId}/orders", httpx.Org(p, httpx.OwnerOrStaff, httpx.NoLoad, h.orgOrders))
}

// create: 401 (pipeline), 404 unless the event is published, 400 for the key and the body,
// then the service (400 for lines that don't fit the event, 409 for state).
func (h handlers) create(c *httpx.Ctx) error {
	eventID := c.PathValue("eventId")
	if err := h.svc.RequirePublished(c.Context(), eventID); err != nil {
		return err
	}
	key := c.R.Header.Get("Idempotency-Key")
	if !idem.ValidKey(key) {
		return apperr.Invalid("Idempotency-Key header must be 1 to 255 printable ASCII characters")
	}
	var b struct {
		Items []Line `json:"items"`
	}
	if err := c.Decode(&b); err != nil {
		return err
	}
	status, body, err := h.svc.Create(c.Context(), c.Caller.UserID, eventID, key, b.Items)
	if err != nil {
		return err
	}
	return c.JSON(status, json.RawMessage(body)) // byte for byte what was stored under the key
}

func (h handlers) get(c *httpx.Ctx) error {
	v, err := h.svc.Get(c.Context(), c.Caller.UserID, c.PathValue("orderId"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, v)
}

func orderSeq(o Order) int64   { return o.Seq }
func ticketSeq(t Ticket) int64 { return t.Seq }

func (h handlers) myOrders(c *httpx.Ctx) error {
	req, err := c.PageParams()
	if err != nil {
		return err
	}
	rows, err := h.svc.BuyerOrders(c.Context(), c.Caller.UserID, req.After, req.Fetch())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpx.NewPage(c, req, rows, orderSeq))
}

func (h handlers) myTickets(c *httpx.Ctx) error {
	req, err := c.PageParams()
	if err != nil {
		return err
	}
	rows, err := h.svc.HolderTickets(c.Context(), c.Caller.Email, req.After, req.Fetch())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpx.NewPage(c, req, rows, ticketSeq))
}

func (h handlers) orgOrders(c *httpx.Ctx, _ struct{}) error {
	req, err := c.PageParams()
	if err != nil {
		return err
	}
	rows, err := h.svc.OrgOrders(c.Context(), c.OrgID, c.Caller.UserID, c.Role, req.After, req.Fetch())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpx.NewPage(c, req, rows, orderSeq))
}
