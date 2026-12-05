package orgs

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

var errNoRows = errors.New("not found")

// PG is the Postgres Store.
type PG struct{}

func (PG) MemberRole(ctx context.Context, q db.Q, orgID, userID string) (string, error) {
	var role string
	err := q.QueryRow(ctx, `SELECT role FROM memberships WHERE org_id = $1 AND user_id = $2`, orgID, userID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errNoRows
	}
	return role, err
}
