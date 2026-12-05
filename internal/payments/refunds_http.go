package payments

import (
	"encoding/json"
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
	"github.com/snowtheghost/gatehouse/internal/platform/idem"
)

type refundHandlers struct{ svc *Refunds }

// RegisterRefunds mounts the refund and ledger routes (piece 6). Both are owner only:
// httpx.Org answers 401, then 404 (not a member, or the order is not this org's), then 403.
func RegisterRefunds(mux *http.ServeMux, p *httpx.Pipeline, svc *Refunds) {
	h := refundHandlers{svc: svc}
	mux.Handle("POST /api/orgs/{orgId}/orders/{orderId}/refunds", httpx.Org(p, httpx.OwnerOnly, h.loadOrder, h.refund))
	mux.Handle("GET /api/orgs/{orgId}/ledger", httpx.Org(p, httpx.OwnerOnly, httpx.NoLoad, h.ledger))
}

func (h refundHandlers) loadOrder(c *httpx.Ctx) (orders.Order, error) {
	return h.svc.Order(c.Context(), c.OrgID, c.PathValue("orderId"))
}

// refund: 400 for the key and the body, then the service (409 for state, 400 for tickets
// that are not this order's).
func (h refundHandlers) refund(c *httpx.Ctx, o orders.Order) error {
	key := c.R.Header.Get("Idempotency-Key")
	if !idem.ValidKey(key) {
		return apperr.Invalid("Idempotency-Key header must be 1 to 255 printable ASCII characters")
	}
	var b struct {
		TicketIDs []string `json:"ticket_ids"`
	}
	if err := c.Decode(&b); err != nil {
		return err
	}
	status, body, err := h.svc.Refund(c.Context(), c.Caller.UserID, c.OrgID, o.ID, key, b.TicketIDs)
	if err != nil {
		return err
	}
	return c.JSON(status, json.RawMessage(body)) // byte for byte what was stored under the key
}

// ledgerPage is the ledger body: {items, next_cursor, summary}.
type ledgerPage struct {
	httpx.Page[LedgerEntry]
	Summary LedgerSummary `json:"summary"`
}

func ledgerSeq(e LedgerEntry) int64 { return e.Seq }

func (h refundHandlers) ledger(c *httpx.Ctx, _ struct{}) error {
	req, err := c.PageParams()
	if err != nil {
		return err
	}
	rows, summary, err := h.svc.Ledger(c.Context(), c.OrgID, req.After, req.Fetch())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, ledgerPage{Page: httpx.NewPage(c, req, rows, ledgerSeq), Summary: summary})
}
