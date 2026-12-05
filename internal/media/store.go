package media

import (
	"context"
	"errors"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

var errNoRows = errors.New("not found")

// Store is what the media service needs from storage.
type Store interface {
	// LockEventStatus locks the event row (orgID-scoped) and returns its status; errNoRows if absent.
	LockEventStatus(ctx context.Context, q db.Q, orgID, eventID string) (string, error)
	// SetCover replaces the event's cover (orgID-scoped).
	SetCover(ctx context.Context, q db.Q, orgID, eventID string, c Cover) error
	// PublishedCover returns the cover of a published event; errNoRows if the event is not
	// published or has no cover.
	PublishedCover(ctx context.Context, q db.Q, eventID string) (Cover, error)
}
