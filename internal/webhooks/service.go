package webhooks

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

type Service struct {
	pool  *pgxpool.Pool
	store Store
}

func NewService(pool *pgxpool.Pool, store Store) *Service { return &Service{pool: pool, store: store} }

// WebhookInOrg is the scoped loader for /orgs/{orgId}/webhooks/{webhookId}, else 404 (T2).
func (s *Service) WebhookInOrg(ctx context.Context, q db.Q, orgID, webhookID string) (Webhook, error) {
	if !ids.Plausible(webhookID) {
		return Webhook{}, apperr.NotFoundf("webhook")
	}
	w, err := s.store.WebhookInOrg(ctx, q, orgID, webhookID)
	if errors.Is(err, errNoRows) {
		return w, apperr.NotFoundf("webhook")
	}
	return w, err
}

// Emit records one logical webhook event inside the caller's transaction tx: one outbox
// row per webhook of orgID subscribed to eventType, all sharing one event id (the "id" the
// receiver sees, the same on every retry). If tx rolls back, nothing is sent; if it commits,
// piece 12's worker delivers each row. It never does network I/O, so it can't slow or fail
// the request. data is the API objects for the resource, e.g. map[string]any{"order": o};
// every "code" field is stripped from it, at any depth (T17).
func (s *Service) Emit(ctx context.Context, tx db.Q, orgID, eventType string, data any) error {
	hooks, err := s.store.SubscribedIDs(ctx, tx, orgID, eventType)
	if err != nil || len(hooks) == 0 {
		return err
	}
	clean, err := StripCodes(data)
	if err != nil {
		return err
	}
	eventID := ids.New("whevt")
	payload, err := json.Marshal(Payload{ID: eventID, Type: eventType, CreatedAt: clock.T(clock.Now()), Data: clean})
	if err != nil {
		return err
	}
	for _, h := range hooks {
		if err := s.store.InsertOutbox(ctx, tx, ids.New(ids.WebhookEv), eventID, h, orgID, eventType, payload); err != nil {
			return err
		}
	}
	return nil
}
