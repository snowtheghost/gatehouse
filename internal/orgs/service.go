package orgs

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

type Service struct {
	pool  *pgxpool.Pool
	store Store
}

func NewService(pool *pgxpool.Pool, store Store) *Service { return &Service{pool: pool, store: store} }

// MemberRole implements httpx.MembershipFinder: the caller's role in orgID, or 404 when
// the org doesn't exist or the caller isn't a member (indistinguishable, T2).
func (s *Service) MemberRole(ctx context.Context, orgID, userID string) (httpx.Role, error) {
	if !ids.Plausible(orgID) {
		return "", apperr.NotFoundf("organization")
	}
	role, err := s.store.MemberRole(ctx, s.pool, orgID, userID)
	if errors.Is(err, errNoRows) {
		return "", apperr.NotFoundf("organization")
	}
	return httpx.Role(role), err
}
