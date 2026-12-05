// Package payments is payments and the ledger: pay an order with the mock card, refunds, the ledger with its summary (pieces 5 and 6).
package payments

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

type handlers struct{ svc *Service }

// Register mounts this domain's routes.
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service) {
	h := handlers{svc: svc}
	mux.Handle("POST /api/orders/{orderId}/pay", p.Authed(h.pay))
	mux.Handle("POST /api/orders/{orderId}/cancel", p.Authed(h.cancel))
}

// pay: 401 (pipeline), 404 and 403 (RequireBuyer), then the body (400, invalid_card), then
// the service (409 invalid_order_state, 402 payment_declined). The card number is never
// logged (the request log has method, path and status only) and never stored (T10).
func (h handlers) pay(c *httpx.Ctx) error {
	orderID := c.PathValue("orderId")
	if err := h.svc.RequireBuyer(c.Context(), c.Caller.UserID, orderID); err != nil {
		return err
	}
	var b struct {
		CardNumber any `json:"card_number"` // any JSON value: a non-string is invalid_card, not a decode error
	}
	if err := c.Decode(&b); err != nil {
		return err
	}
	card, err := ParseCard(b.CardNumber)
	if err != nil {
		return err
	}
	v, err := h.svc.Pay(c.Context(), c.Caller.UserID, orderID, card)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, v)
}

// cancel: 401 (pipeline), then the service (404, 403, 409). The route takes no body.
func (h handlers) cancel(c *httpx.Ctx) error {
	o, err := h.svc.Cancel(c.Context(), c.Caller.UserID, c.PathValue("orderId"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, struct {
		Order orders.Order `json:"order"`
	}{o})
}
