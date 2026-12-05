package orders

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// ticket is GET /api/tickets/{ticketId}: 401 (pipeline), 404 unless the caller holds it,
// then {ticket} with its code (the holder may see it).
func (h handlers) ticket(c *httpx.Ctx) error {
	t, err := h.svc.HeldTicket(c.Context(), c.Caller.Email, c.PathValue("ticketId"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]Ticket{"ticket": t})
}

// transfer is POST /api/tickets/{ticketId}/transfer, in the spec's order: 401 (pipeline),
// 404 unless the caller holds the ticket (checked before the body is read, and again under
// the lock), 400 for the body, then the service. The ticket comes back without its code
// (D34).
func (h handlers) transfer(c *httpx.Ctx) error {
	ticketID := c.PathValue("ticketId")
	if _, err := h.svc.HeldTicket(c.Context(), c.Caller.Email, ticketID); err != nil {
		return err
	}
	var b struct {
		ToEmail string `json:"to_email"`
	}
	if err := c.Decode(&b); err != nil {
		return err
	}
	t, err := h.svc.Transfer(c.Context(), c.Caller.Email, ticketID, b.ToEmail)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]Ticket{"ticket": t})
}
