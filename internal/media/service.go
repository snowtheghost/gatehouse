package media

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

type Service struct {
	pool   *pgxpool.Pool
	store  Store
	events *events.Service
}

func NewService(pool *pgxpool.Pool, store Store, ev *events.Service) *Service {
	return &Service{pool: pool, store: store, events: ev}
}

// Event is the load step for the upload route: events.EventForCaller, 404 unless the event
// is orgID's and the caller covers it (Addendum A rule 8).
func (s *Service) Event(ctx context.Context, orgID, userID string, role httpx.Role, eventID string) (events.Event, error) {
	return s.events.EventForCaller(ctx, orgID, userID, role, eventID)
}

// SetCover checks the file (413, then 400 by content), then, under the event's row lock,
// refuses a cancelled event (409) and replaces the cover. It returns the cover_url.
func (s *Service) SetCover(ctx context.Context, orgID, eventID string, data []byte) (string, error) {
	mime, err := Detect(data)
	if err != nil {
		return "", err
	}
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		status, err := s.store.LockEventStatus(ctx, tx, orgID, eventID)
		if errors.Is(err, errNoRows) {
			return apperr.NotFoundf("event")
		}
		if err != nil {
			return err
		}
		if err := CheckUploadable(status); err != nil {
			return err
		}
		return s.store.SetCover(ctx, tx, orgID, eventID, Cover{MIME: mime, Data: data})
	})
	if err != nil {
		return "", err
	}
	return URL(eventID), nil
}

// PublishedCover returns the cover of a published event; 404 if the event is unknown, not
// published, or has no cover.
func (s *Service) PublishedCover(ctx context.Context, eventID string) (Cover, error) {
	if !ids.Plausible(eventID) {
		return Cover{}, apperr.NotFoundf("cover")
	}
	c, err := s.store.PublishedCover(ctx, s.pool, eventID)
	if errors.Is(err, errNoRows) {
		return c, apperr.NotFoundf("cover")
	}
	return c, err
}
