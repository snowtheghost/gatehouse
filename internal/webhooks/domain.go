// Package webhooks is webhook subscriptions and the outbox. Piece 1 provides Emit (every
// domain calls it inside its own transaction) and the scoped loader; piece 12 adds the
// routes, the private-address block and the delivery worker that reads the outbox.
package webhooks

import (
	"encoding/json"

	"github.com/snowtheghost/gatehouse/internal/platform/clock"
)

// Event types.
const (
	OrderPaid        = "order.paid"
	OrderRefunded    = "order.refunded"
	TicketCheckedIn  = "ticket.checked_in"
	WaitlistPromoted = "waitlist.promoted"
	EventCancelled   = "event.cancelled"
)

// Webhook is a subscription. Secret is shown only once, at creation, so it is never in JSON.
type Webhook struct {
	Seq       int64      `json:"-"`
	ID        string     `json:"id"`
	OrgID     string     `json:"org_id"`
	URL       string     `json:"url"`
	Events    []string   `json:"events"`
	Secret    string     `json:"-"`
	CreatedAt clock.Time `json:"created_at"`
}

// Payload is the delivered body: {"id","type","created_at","data"}.
type Payload struct {
	ID        string     `json:"id"`
	Type      string     `json:"type"`
	CreatedAt clock.Time `json:"created_at"`
	Data      any        `json:"data"`
}

// StripCodes returns data as generic JSON with every "code" field removed at any depth,
// so ticket codes never leave in a webhook (T17).
func StripCodes(data any) (any, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	return strip(v), nil
}

func strip(v any) any {
	switch x := v.(type) {
	case map[string]any:
		delete(x, "code")
		for k, e := range x {
			x[k] = strip(e)
		}
	case []any:
		for i, e := range x {
			x[i] = strip(e)
		}
	}
	return v
}
