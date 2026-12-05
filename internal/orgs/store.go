package orgs

import (
	"context"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

// Store is what the orgs service needs from storage.
type Store interface {
	// MemberRole returns the user's role in the org, or errNoRows when the org doesn't
	// exist or the user isn't a member.
	MemberRole(ctx context.Context, q db.Q, orgID, userID string) (string, error)
}
