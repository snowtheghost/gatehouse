package media

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// PG is the Postgres Store. Covers are the cover, cover_mime and cover_updated_at columns
// of the events table; media is the only writer of those columns.
type PG struct{}

func (PG) LockEventStatus(ctx context.Context, q db.Q, orgID, eventID string) (string, error) {
	var status string
	err := q.QueryRow(ctx, `SELECT status FROM events WHERE org_id = $1 AND id = $2 FOR UPDATE`, orgID, eventID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errNoRows
	}
	return status, err
}

func (PG) SetCover(ctx context.Context, q db.Q, orgID, eventID string, c Cover) error {
	_, err := q.Exec(ctx, `UPDATE events SET cover = $3, cover_mime = $4, cover_updated_at = now()
		WHERE org_id = $1 AND id = $2`, orgID, eventID, c.Data, c.MIME)
	return err
}

func (PG) PublishedCover(ctx context.Context, q db.Q, eventID string) (Cover, error) {
	var c Cover
	err := q.QueryRow(ctx, `SELECT cover_mime, cover FROM events
		WHERE id = $1 AND status = 'published' AND cover IS NOT NULL`, eventID).Scan(&c.MIME, &c.Data)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, errNoRows
	}
	return c, err
}
