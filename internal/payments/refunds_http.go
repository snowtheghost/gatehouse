package payments

import (
	"encoding/json"
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
	"github.com/snowtheghost/gatehouse/internal/platform/idem"
	"github.com/snowtheghost/gatehouse/internal/teams"
)

type refundHandlers struct{ svc *Refunds }

// RegisterRefunds mounts the refund and ledger routes (piece 6). Both admit owners and
// staff; the load step then decides by the team scope (Addendum A, "Leads"): httpx.Org
// answers 401, then 404 (not a member, or the order is not this org's), then the load
// step's 404 (an event the caller cannot see) and 403 (owner or lead only, D15 and D16),
// before the body or the query is read.
func RegisterRefunds(mux *http.ServeMux, p *httpx.Pipeline, svc *Refunds) {
	h := refundHandlers{svc: svc}
	mux.Handle("POST /api/orgs/{orgId}/orders/{orderId}/refunds", httpx.Org(p, httpx.OwnerOrStaff, h.loadOrder, h.refund))
	mux.Handle("GET /api/orgs/{orgId}/ledger", httpx.Org(p, httpx.OwnerOrStaff, h.ledgerScope, h.ledger))
}

func (h refundHandlers) loadOrder(c *httpx.Ctx) (orders.Order, error) {
	return h.svc.Order(c.Context(), c.OrgID, c.PathValue("orderId"), c.Caller.UserID, c.Role)
}

func (h refundHandlers) ledgerScope(c *httpx.Ctx) (teams.Scope, error) {
	return h.svc.LedgerScope(c.Context(), c.OrgID, c.Caller.UserID, c.Role)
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
	status, body, err := h.svc.Refund(c.Context(), c.Caller.UserID, c.OrgID, o, key, b.TicketIDs)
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

func (h refundHandlers) ledger(c *httpx.Ctx, sc teams.Scope) error {
	req, err := c.PageParams()
	if err != nil {
		return err
	}
	rows, summary, err := h.svc.Ledger(c.Context(), c.OrgID, sc, req.After, req.Fetch())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, ledgerPage{Page: httpx.NewPage(c, req, rows, ledgerSeq), Summary: summary})
}
