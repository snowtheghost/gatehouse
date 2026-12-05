package webhooks

import (
	"context"
	"errors"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

var errNoRows = errors.New("not found")

// Store is what the webhooks service needs from storage.
type Store interface {
	WebhookInOrg(ctx context.Context, q db.Q, orgID, webhookID string) (Webhook, error) // errNoRows
	SubscribedIDs(ctx context.Context, q db.Q, orgID, eventType string) ([]string, error)
	InsertOutbox(ctx context.Context, q db.Q, rowID, eventID, webhookID, orgID, eventType string, payload []byte) error
}
