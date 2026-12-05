package webhooks

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

// Sender posts one signed delivery and returns the response status, or nil if there was none.
type Sender interface {
	Send(ctx context.Context, url string, timestamp int64, signature string, body []byte) *int
}

type Service struct {
	pool      *pgxpool.Pool
	store     Store
	guard     Guard
	sender    Sender
	retryBase time.Duration
}

// NewService returns the service with the spec's defaults: no allowed hosts, a 2 s retry
// base. main calls WithDelivery to apply the environment.
func NewService(pool *pgxpool.Pool, store Store) *Service {
	return (&Service{pool: pool, store: store}).WithDelivery(nil, 2*time.Second)
}

// WithDelivery sets WEBHOOK_ALLOWED_HOSTS (lowercased) and WEBHOOK_RETRY_BASE_SECONDS.
func (s *Service) WithDelivery(allowedHosts []string, retryBase time.Duration) *Service {
	s.guard = NewGuard(allowedHosts)
	s.sender = NewHTTPSender(s.guard)
	s.retryBase = retryBase
	return s
}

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

// Find loads a webhook of orgID for a route, else 404.
func (s *Service) Find(ctx context.Context, orgID, webhookID string) (Webhook, error) {
	return s.WebhookInOrg(ctx, s.pool, orgID, webhookID)
}

// Create registers a webhook and returns it with its secret, the only time the secret
// leaves the server (T19).
func (s *Service) Create(ctx context.Context, orgID, rawURL string, events []string) (Webhook, string, error) {
	u, err := ParseURL(rawURL)
	if err != nil {
		return Webhook{}, "", err
	}
	events, err = ValidateEvents(events)
	if err != nil {
		return Webhook{}, "", err
	}
	if err := s.guard.CheckRegistration(ctx, u.Hostname()); err != nil {
		return Webhook{}, "", apperr.Invalid("url must not point to a private, loopback, link-local or metadata address")
	}
	w := Webhook{ID: ids.New(ids.Webhook), OrgID: orgID, URL: rawURL, Events: events, Secret: hex.EncodeToString(ids.Secret(32))}
	w, err = s.store.InsertWebhook(ctx, s.pool, w)
	return w, w.Secret, err
}

func (s *Service) List(ctx context.Context, orgID string, page httpx.PageReq) ([]Webhook, error) {
	return s.store.ListWebhooks(ctx, s.pool, orgID, page)
}

// Delete removes the webhook; nothing more is delivered to it.
func (s *Service) Delete(ctx context.Context, orgID, webhookID string) error {
	err := s.store.DeleteWebhook(ctx, s.pool, orgID, webhookID)
	if errors.Is(err, errNoRows) {
		return apperr.NotFoundf("webhook")
	}
	return err
}

func (s *Service) Deliveries(ctx context.Context, orgID, webhookID string, page httpx.PageReq) ([]Delivery, error) {
	return s.store.ListDeliveries(ctx, s.pool, orgID, webhookID, page)
}

// Emit records one logical webhook event inside the caller's transaction tx: one outbox
// row per webhook of orgID subscribed to eventType, all sharing one event id (the "id" the
// receiver sees, the same on every retry). If tx rolls back, nothing is sent; if it commits,
// the delivery worker sends each row. It never does network I/O, so it can't slow or fail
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

// DeliverNext claims one due outbox row, sends it, records the attempt and moves the row on,
// all in one transaction. The row stays locked while it is sent, so with any number of
// workers in any number of processes each attempt happens once; if the process dies
// mid-send, the transaction rolls back and the row is sent again later with the same id.
// It reports whether there was a row.
func (s *Service) DeliverNext(ctx context.Context) (bool, error) {
	found := false
	err := db.InTxOnce(ctx, s.pool, func(tx pgx.Tx) error { // once: fn sends HTTP, so a retry could deliver twice
		job, err := s.store.ClaimDue(ctx, tx)
		if errors.Is(err, errNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		attempt := job.Attempts + 1
		ts := time.Now().Unix()
		status := s.sender.Send(ctx, job.URL, ts, Sign(job.Secret, ts, job.Payload), job.Payload)
		state, retryIn := Outcome(attempt, status, s.retryBase)
		return s.store.RecordAttempt(ctx, tx, job, ids.New(ids.Delivery), attempt, status, state, retryIn)
	})
	return found, err
}

// pollEvery is how often an idle worker looks for due rows.
const pollEvery = 250 * time.Millisecond

// Run starts n delivery workers and returns a function that waits for them. When ctx is
// cancelled each worker stops claiming rows, but a delivery already in flight finishes and
// is recorded, so a graceful restart sends nothing twice.
func (s *Service) Run(ctx context.Context, n int) (wait func()) {
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				found, err := s.DeliverNext(context.WithoutCancel(ctx))
				if err != nil {
					slog.Error("webhook delivery", "err", err.Error()) // a database error; never the payload, URL or secret
				}
				if found && err == nil {
					continue
				}
				select {
				case <-ctx.Done():
				case <-time.After(pollEvery):
				}
			}
		}()
	}
	return wg.Wait
}
