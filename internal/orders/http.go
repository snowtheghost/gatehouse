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
	// Addendum B: the current holder's ticket routes (transfer_http.go).
	mux.Handle("GET /api/tickets/{ticketId}", p.Authed(h.ticket))
	mux.Handle("POST /api/tickets/{ticketId}/transfer", p.Authed(h.transfer))
}

// create: 401 (pipeline); then a well-formed request goes to the service, which replays a
// stored response first (D43) and otherwise answers 404 unless the event is published, 400
// for lines that don't fit the event, 409 for state. The key and the body are read before
// the 404 only so that a replay can be recognised; a malformed one can be no replay, so it
// gets today's order: 404 unless the event is published, then 400 for the key, then the body.
func (h handlers) create(c *httpx.Ctx) error {
	eventID := c.PathValue("eventId")
	key := c.R.Header.Get("Idempotency-Key")
	var b struct {
		Items     []LineIn `json:"items"`
		PromoCode *string  `json:"promo_code"` // optional; null is no code (D25)
	}
	bodyErr := c.Decode(&b)
	if !idem.ValidKey(key) || bodyErr != nil {
		if err := h.svc.RequirePublished(c.Context(), eventID); err != nil {
			return err
		}
		if !idem.ValidKey(key) {
			return apperr.Invalid("Idempotency-Key header must be 1 to 255 printable ASCII characters")
		}
		return bodyErr
	}
	status, body, err := h.svc.Create(c.Context(), c.Caller.UserID, eventID, key, b.Items, b.PromoCode)
	if err != nil {
		return err
	}
	return c.JSON(status, json.RawMessage(body)) // byte for byte what was stored under the key
}

func (h handlers) get(c *httpx.Ctx) error {
	v, err := h.svc.Get(c.Context(), c.Caller.UserID, c.Caller.Email, c.PathValue("orderId"))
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
	rows, err := h.svc.BuyerOrders(c.Context(), c.Caller.UserID, c.Caller.Email, req.After, req.Fetch())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpx.NewPage(c, req, rows, func(o BuyerOrder) int64 { return o.Seq }))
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
