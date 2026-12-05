package webhooks

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// PG is the Postgres Store.
type PG struct{}

func (PG) WebhookInOrg(ctx context.Context, q db.Q, orgID, webhookID string) (Webhook, error) {
	var w Webhook
	err := q.QueryRow(ctx, `SELECT seq, id, org_id, url, events, secret, created_at FROM webhooks
		WHERE org_id = $1 AND id = $2`, orgID, webhookID).
		Scan(&w.Seq, &w.ID, &w.OrgID, &w.URL, &w.Events, &w.Secret, &w.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return w, errNoRows
	}
	return w, err
}

func (PG) SubscribedIDs(ctx context.Context, q db.Q, orgID, eventType string) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT id FROM webhooks WHERE org_id = $1 AND $2 = ANY(events) ORDER BY seq`, orgID, eventType)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (PG) InsertOutbox(ctx context.Context, q db.Q, rowID, eventID, webhookID, orgID, eventType string, payload []byte) error {
	_, err := q.Exec(ctx, `INSERT INTO webhook_events (id, event_id, webhook_id, org_id, type, payload)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (event_id, webhook_id) DO NOTHING`,
		rowID, eventID, webhookID, orgID, eventType, payload)
	return err
}
