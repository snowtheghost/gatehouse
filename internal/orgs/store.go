package orgs

import (
	"context"
	"errors"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

var (
	errNoRows        = errors.New("not found")
	errSlugTaken     = errors.New("slug taken")
	errAlreadyMember = errors.New("already a member")
)

// Store is what the orgs service needs from storage. Every method on an org's data takes
// its orgID and filters by it in SQL.
type Store interface {
	// MemberRole returns the user's role in the org, or errNoRows when the org doesn't
	// exist or the user isn't a member.
	MemberRole(ctx context.Context, q db.Q, orgID, userID string) (Role, error)
	CreateOrg(ctx context.Context, q db.Q, id, name, slug string) (Org, error) // errSlugTaken
	Org(ctx context.Context, q db.Q, orgID string) (Org, error)                // errNoRows
	// OrgsOf lists the orgs userID belongs to with its role, oldest org first, after the cursor seq.
	OrgsOf(ctx context.Context, q db.Q, userID string, after int64, limit int) ([]MyOrg, error)
	AddMember(ctx context.Context, q db.Q, orgID, userID string, role Role) error // errAlreadyMember
	Member(ctx context.Context, q db.Q, orgID, userID string) (Member, error)     // errNoRows
	// Members lists the org's members, oldest membership first, after the cursor seq.
	Members(ctx context.Context, q db.Q, orgID string, after int64, limit int) ([]Member, error)
	// LockOwners locks every owner row of the org (FOR UPDATE, ascending user id) and
	// returns their user ids. The rows stay owners until the caller's transaction ends.
	LockOwners(ctx context.Context, q db.Q, orgID string) ([]string, error)
	LockMember(ctx context.Context, q db.Q, orgID, userID string) (Role, error) // errNoRows
	SetRole(ctx context.Context, q db.Q, orgID, userID string, role Role) error
	RemoveMember(ctx context.Context, q db.Q, orgID, userID string) error
}
