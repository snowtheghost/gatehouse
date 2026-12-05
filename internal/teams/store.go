package teams

import (
	"context"
	"errors"

	"github.com/snowtheghost/gatehouse/internal/platform/db"
)

var (
	errNoRows        = errors.New("not found")
	errAlreadyMember = errors.New("already a member")
)

// Store is what the teams service needs from storage. Every method takes the org id and
// filters by it in SQL.
type Store interface {
	// LockTree takes the org's team tree lock for the rest of the transaction: exclusive
	// for create, PATCH and DELETE of a team, shared for member add and remove.
	LockTree(ctx context.Context, q db.Q, orgID string) error
	LockTreeShared(ctx context.Context, q db.Q, orgID string) error
	// Tree returns every team of the org as id -> parent id ("" for a root).
	Tree(ctx context.Context, q db.Q, orgID string) (Tree, error)
	// ScopeRows returns the union of the subtrees of the teams userID belongs to.
	ScopeRows(ctx context.Context, q db.Q, orgID, userID string) ([]ScopeRow, error)
	Team(ctx context.Context, q db.Q, orgID, teamID string) (Team, error) // errNoRows
	LockTeam(ctx context.Context, q db.Q, orgID, teamID string) error     // FOR UPDATE; errNoRows
	InsertTeam(ctx context.Context, q db.Q, t Team) (Team, error)
	UpdateTeam(ctx context.Context, q db.Q, t Team) (Team, error) // name and parent
	HasChildrenOrEvents(ctx context.Context, q db.Q, orgID, teamID string) (bool, error)
	DeleteTeam(ctx context.Context, q db.Q, orgID, teamID string) error
	// Teams lists the org's teams, oldest first, after the cursor seq.
	Teams(ctx context.Context, q db.Q, orgID string, after int64, limit int) ([]Team, error)
	// LockOrgMember locks the user's org membership row (FOR UPDATE); errNoRows when they
	// are not a member of the org.
	LockOrgMember(ctx context.Context, q db.Q, orgID, userID string) error
	// UserTeams returns the ids of the teams userID belongs to.
	UserTeams(ctx context.Context, q db.Q, orgID, userID string) ([]string, error)
	AddMember(ctx context.Context, q db.Q, orgID, teamID, userID, role string) error  // errAlreadyMember
	Member(ctx context.Context, q db.Q, orgID, teamID, userID string) (Member, error) // errNoRows
	// Members lists the team's members, oldest first, after the cursor seq.
	Members(ctx context.Context, q db.Q, orgID, teamID string, after int64, limit int) ([]Member, error)
	RemoveMember(ctx context.Context, q db.Q, orgID, teamID, userID string) error
}
