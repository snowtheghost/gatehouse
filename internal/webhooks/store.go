package webhooks

import (
	"context"
	"errors"
	"time"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

var errNoRows = errors.New("not found")

// Store is what the webhooks service needs from storage. Every method on a webhook or its
// deliveries takes the org id and filters by it in SQL (T2). ClaimDue is the one exception:
// the worker serves every org.
type Store interface {
	WebhookInOrg(ctx context.Context, q db.Q, orgID, webhookID string) (Webhook, error) // errNoRows
	// SubscribedIDs: the webhooks of orgID subscribed to eventType that receive it for eventID now.
	SubscribedIDs(ctx context.Context, q db.Q, orgID, eventID, eventType string) ([]string, error)
	InsertOutbox(ctx context.Context, q db.Q, rowID, eventID, webhookID, orgID, eventType string, payload []byte) error

	InsertWebhook(ctx context.Context, q db.Q, w Webhook) (Webhook, error)
	ListWebhooks(ctx context.Context, q db.Q, orgID string, lead *string, page httpx.PageReq) ([]Webhook, error)
	DeleteWebhook(ctx context.Context, q db.Q, orgID, webhookID string) error // errNoRows
	ListDeliveries(ctx context.Context, q db.Q, orgID, webhookID string, page httpx.PageReq) ([]Delivery, error)

	// ClaimDue locks the oldest due pending outbox row (skipping rows another worker holds)
	// and its webhook, until the transaction ends. errNoRows when nothing is due.
	ClaimDue(ctx context.Context, q db.Q) (Job, error)
	// RecordAttempt stores one attempt and moves the outbox row to state (retrying after
	// retryIn when still pending).
	RecordAttempt(ctx context.Context, q db.Q, job Job, deliveryID string, attempt int, status *int, state string, retryIn time.Duration) error
}
