package webhooks

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// PG is the Postgres Store.
type PG struct{}

func (PG) WebhookInOrg(ctx context.Context, q db.Q, orgID, webhookID string) (Webhook, error) {
	var w Webhook
	err := q.QueryRow(ctx, `SELECT seq, id, org_id, url, events, secret, created_at, lead_user_id FROM webhooks
		WHERE org_id = $1 AND id = $2`, orgID, webhookID).
		Scan(&w.Seq, &w.ID, &w.OrgID, &w.URL, &w.Events, &w.Secret, &w.CreatedAt, &w.LeadUserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return w, errNoRows
	}
	return w, err
}

// SubscribedIDs is who receives one event of eventID right now (Addendum A, "Leads"). An
// owner's webhook (lead_user_id NULL) receives everything. A lead's webhook receives it only
// if its lead leads the event at this moment, in the caller's transaction: "leads" is T1's
// Scope rule (the event's team is in the subtree of a team where they are lead), read from
// the other end: walk up from the event's team to the root, and keep the leads of any team
// on that path. No team: an empty path, so only owners' webhooks. A former lead has no
// team_members row, so their webhook matches nothing. UNION (not UNION ALL) ends the walk
// even on a cycle T1 never lets happen.
func (PG) SubscribedIDs(ctx context.Context, q db.Q, orgID, eventID, eventType string) ([]string, error) {
	rows, err := q.Query(ctx, `WITH RECURSIVE up (id, parent) AS (
			SELECT t.id, t.parent_team_id FROM events e JOIN teams t ON t.id = e.team_id AND t.org_id = e.org_id
			WHERE e.org_id = $1 AND e.id = $2
			UNION
			SELECT t.id, t.parent_team_id FROM teams t JOIN up ON t.id = up.parent WHERE t.org_id = $1
		)
		SELECT w.id FROM webhooks w
		WHERE w.org_id = $1 AND $3 = ANY(w.events)
			AND (w.lead_user_id IS NULL OR w.lead_user_id IN (
				SELECT m.user_id FROM team_members m JOIN up ON m.team_id = up.id WHERE m.org_id = $1 AND m.role = 'lead'))
		ORDER BY w.seq`, orgID, eventID, eventType)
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

func (PG) InsertWebhook(ctx context.Context, q db.Q, w Webhook) (Webhook, error) {
	err := q.QueryRow(ctx, `INSERT INTO webhooks (id, org_id, url, events, secret, lead_user_id) VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING seq, created_at`, w.ID, w.OrgID, w.URL, w.Events, w.Secret, w.LeadUserID).Scan(&w.Seq, &w.CreatedAt)
	return w, err
}

// ListWebhooks lists every webhook of orgID when lead is nil (an org owner), else only the
// ones lead created.
func (PG) ListWebhooks(ctx context.Context, q db.Q, orgID string, lead *string, page httpx.PageReq) ([]Webhook, error) {
	rows, err := q.Query(ctx, `SELECT seq, id, org_id, url, events, created_at FROM webhooks
		WHERE org_id = $1 AND ($2::text IS NULL OR lead_user_id = $2) AND seq > $3 ORDER BY seq LIMIT $4`,
		orgID, lead, page.After, page.Fetch())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Webhook, error) {
		var w Webhook
		err := r.Scan(&w.Seq, &w.ID, &w.OrgID, &w.URL, &w.Events, &w.CreatedAt)
		return w, err
	})
}

// DeleteWebhook removes the webhook; its outbox rows and deliveries go with it (ON DELETE
// CASCADE), so nothing more is sent. It waits for a delivery in flight to finish.
func (PG) DeleteWebhook(ctx context.Context, q db.Q, orgID, webhookID string) error {
	tag, err := q.Exec(ctx, `DELETE FROM webhooks WHERE org_id = $1 AND id = $2`, orgID, webhookID)
	if err == nil && tag.RowsAffected() == 0 {
		return errNoRows
	}
	return err
}

func (PG) ListDeliveries(ctx context.Context, q db.Q, orgID, webhookID string, page httpx.PageReq) ([]Delivery, error) {
	rows, err := q.Query(ctx, `SELECT d.seq, d.id, e.event_id, e.type, d.attempt, d.status_code, d.created_at
		FROM webhook_deliveries d JOIN webhook_events e ON e.id = d.webhook_event_id
		WHERE e.org_id = $1 AND d.webhook_id = $2 AND d.seq > $3 ORDER BY d.seq LIMIT $4`,
		orgID, webhookID, page.After, page.Fetch())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Delivery, error) {
		var d Delivery
		err := r.Scan(&d.Seq, &d.ID, &d.EventID, &d.Type, &d.Attempt, &d.StatusCode, &d.CreatedAt)
		return d, err
	})
}

// ClaimDue takes FOR UPDATE on the outbox row, so no other worker (in this process or
// another) can claim it until this transaction ends, and FOR KEY SHARE on the webhook, so a
// DELETE of the webhook waits for the delivery in flight instead of deadlocking with it.
// No org filter, safely: the worker serves every org, never a caller, and each later write
// filters by the row's own org_id.
func (PG) ClaimDue(ctx context.Context, q db.Q) (Job, error) {
	var j Job
	err := q.QueryRow(ctx, `SELECT e.id, e.org_id, e.webhook_id, w.url, w.secret, e.payload, e.attempts
		FROM webhook_events e JOIN webhooks w ON w.id = e.webhook_id AND w.org_id = e.org_id
		WHERE e.status = 'pending' AND e.next_attempt_at <= now()
		ORDER BY e.next_attempt_at, e.seq
		LIMIT 1
		FOR UPDATE OF e SKIP LOCKED
		FOR KEY SHARE OF w SKIP LOCKED`).
		Scan(&j.RowID, &j.OrgID, &j.WebhookID, &j.URL, &j.Secret, &j.Payload, &j.Attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return j, errNoRows
	}
	return j, err
}

func (PG) RecordAttempt(ctx context.Context, q db.Q, job Job, deliveryID string, attempt int, status *int, state string, retryIn time.Duration) error {
	if _, err := q.Exec(ctx, `INSERT INTO webhook_deliveries (id, webhook_id, webhook_event_id, attempt, status_code, created_at)
		VALUES ($1, $2, $3, $4, $5, clock_timestamp())`, deliveryID, job.WebhookID, job.RowID, attempt, status); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `UPDATE webhook_events SET attempts = $3, status = $4,
		next_attempt_at = clock_timestamp() + $5 * interval '1 millisecond'
		WHERE org_id = $1 AND id = $2`, job.OrgID, job.RowID, attempt, state, retryIn.Milliseconds())
	return err
}
