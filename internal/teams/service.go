package teams

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

// Lock order, the same in every transaction that touches teams (and nothing here ever
// locks events, orders or ticket types):
//  1. the org's tree lock (exclusive: create, PATCH, DELETE of a team; shared: member add/remove);
//  2. the target user's memberships row (FOR UPDATE), for the first-team and last-team rules;
//  3. team rows (DELETE locks the team FOR UPDATE; inserts take FOR KEY SHARE through their FKs).
type Service struct {
	pool  *pgxpool.Pool
	store Store
}

func NewService(pool *pgxpool.Pool, store Store) *Service {
	return &Service{pool: pool, store: store}
}

// ScopeFor loads what userID covers and leads in orgID. role is the caller's org role
// from the pipeline (c.Role). Pass the transaction the guarded query runs in, or the pool
// for a plain read. See Scope for how to use it.
func (s *Service) ScopeFor(ctx context.Context, q db.Q, orgID, userID string, role httpx.Role) (Scope, error) {
	if role == httpx.Owner {
		return OwnerScope(), nil
	}
	rows, err := s.store.ScopeRows(ctx, q, orgID, userID)
	if err != nil {
		return Scope{}, err
	}
	return StaffScope(rows), nil
}

// Team is the scoped loader for a team id from a path or a body: 404 not_found unless it
// is a team of orgID (another org's team looks exactly like an unknown id).
func (s *Service) Team(ctx context.Context, orgID, teamID string) (Team, error) {
	return s.team(ctx, s.pool, orgID, teamID)
}

func (s *Service) team(ctx context.Context, q db.Q, orgID, teamID string) (Team, error) {
	if !ids.Plausible(teamID) {
		return Team{}, apperr.NotFoundf("team")
	}
	t, err := s.store.Team(ctx, q, orgID, teamID)
	if errors.Is(err, errNoRows) {
		return t, apperr.NotFoundf("team")
	}
	return t, err
}

// Create makes a team: 404 for a parent that is not a team of the org (D19), 403 unless
// the caller may create there, 400 for the name, 400 team_too_deep.
func (s *Service) Create(ctx context.Context, orgID, callerID string, role httpx.Role, name string, parentID *string) (Team, error) {
	var out Team
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		out = Team{}
		if err := s.store.LockTree(ctx, tx, orgID); err != nil {
			return err
		}
		if parentID != nil {
			if _, err := s.team(ctx, tx, orgID, *parentID); err != nil {
				return err
			}
		}
		sc, err := s.ScopeFor(ctx, tx, orgID, callerID, role)
		if err != nil {
			return err
		}
		if !mayCreate(sc, parentID) {
			return apperr.ForbiddenErr()
		}
		clean, err := NewName(name)
		if err != nil {
			return err
		}
		tree, err := s.store.Tree(ctx, tx, orgID)
		if err != nil {
			return err
		}
		if err := CheckCreate(tree, deref(parentID)); err != nil {
			return err
		}
		out, err = s.store.InsertTeam(ctx, tx, Team{ID: ids.New(idPrefix), OrgID: orgID, Name: clean, ParentTeamID: parentID})
		return err
	})
	return out, err
}

// Patch is a PATCH body: only the fields that were sent are Set; a Set ParentTeamID with
// a nil Value makes the team a root.
type Patch struct {
	Name         Opt[string]
	ParentTeamID Opt[string]
}

// Opt is one field of a PATCH body: Set when the key was sent, Value nil when it was null.
type Opt[T any] struct {
	Set   bool
	Value *T
}

// Update renames and/or moves a team (owner only, checked by the route). 400 when neither
// field is sent, 404 for a parent that is not a team of the org, 400 for the name, then
// 400 team_cycle or team_too_deep.
func (s *Service) Update(ctx context.Context, orgID, teamID string, p Patch) (Team, error) {
	if !p.Name.Set && !p.ParentTeamID.Set {
		return Team{}, apperr.Invalid("send name, parent_team_id or both")
	}
	var out Team
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		out = Team{}
		if err := s.store.LockTree(ctx, tx, orgID); err != nil {
			return err
		}
		t, err := s.team(ctx, tx, orgID, teamID)
		if err != nil {
			return err
		}
		if p.ParentTeamID.Set && p.ParentTeamID.Value != nil {
			if _, err := s.team(ctx, tx, orgID, *p.ParentTeamID.Value); err != nil {
				return err
			}
		}
		if p.Name.Set {
			if t.Name, err = NewName(deref(p.Name.Value)); err != nil {
				return err
			}
		}
		if p.ParentTeamID.Set {
			tree, err := s.store.Tree(ctx, tx, orgID)
			if err != nil {
				return err
			}
			if err := CheckMove(tree, teamID, deref(p.ParentTeamID.Value)); err != nil {
				return err
			}
			t.ParentTeamID = p.ParentTeamID.Value
		}
		out, err = s.store.UpdateTeam(ctx, tx, t)
		return err
	})
	return out, err
}

// Delete removes an empty team and its memberships (owner only, checked by the route).
// 409 team_not_empty while it has child teams or any events, cancelled ones too (D17).
// The team row is locked before the check, so an event being inserted into this team
// either committed first (seen here: 409) or fails its foreign key after the delete.
func (s *Service) Delete(ctx context.Context, orgID, teamID string) error {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.store.LockTree(ctx, tx, orgID); err != nil {
			return err
		}
		if err := s.store.LockTeam(ctx, tx, orgID, teamID); errors.Is(err, errNoRows) {
			return apperr.NotFoundf("team")
		} else if err != nil {
			return err
		}
		has, err := s.store.HasChildrenOrEvents(ctx, tx, orgID, teamID)
		if err != nil {
			return err
		}
		if has {
			return apperr.New(apperr.TeamNotEmpty, "the team still has child teams or events")
		}
		return s.store.DeleteTeam(ctx, tx, orgID, teamID)
	})
}

// Teams lists the org's teams (any org member, D18).
func (s *Service) Teams(ctx context.Context, orgID string, after int64, limit int) ([]Team, error) {
	return s.store.Teams(ctx, s.pool, orgID, after, limit)
}

// Members lists a team's members (any org member, D18).
func (s *Service) Members(ctx context.Context, orgID, teamID string, after int64, limit int) ([]Member, error) {
	return s.store.Members(ctx, s.pool, orgID, teamID, after, limit)
}

// AddMember puts userID in the team with role. In the spec's order: 404 unless the user is
// an org member (D12), 403 unless the caller leads the team (owners always may), 400 for a
// missing user_id, 403 when a lead adds someone not already in a team they lead (this is
// also the first-team rule), 400 for the role, 409 already_member whatever the role.
func (s *Service) AddMember(ctx context.Context, orgID, callerID string, callerRole httpx.Role, teamID, userID, role string) (Added, error) {
	var out Added
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		out = Added{}
		sc, err := s.lockForMembers(ctx, tx, orgID, callerID, callerRole, teamID, userID)
		if err != nil {
			return err
		}
		if !sc.Leads(&teamID) {
			return apperr.ForbiddenErr()
		}
		if userID == "" {
			return apperr.Invalid("user_id is required")
		}
		userTeams, err := s.store.UserTeams(ctx, tx, orgID, userID)
		if err != nil {
			return err
		}
		if !mayAdd(sc, userTeams) {
			return apperr.ForbiddenErr()
		}
		r, err := ParseRole(role)
		if err != nil {
			return err
		}
		if err := s.store.AddMember(ctx, tx, orgID, teamID, userID, r); errors.Is(err, errAlreadyMember) {
			return apperr.New(apperr.AlreadyMember, "user is already in this team")
		} else if err != nil {
			return err
		}
		m, err := s.store.Member(ctx, tx, orgID, teamID, userID)
		out = Added{TeamID: teamID, User: m.User, Role: m.Role}
		return err
	})
	return out, err
}

// RemoveMember takes userID out of the team: 404 unless they are in it, 403 unless the
// caller leads the team, 403 when a lead would take the user out of their last team
// (themselves included).
func (s *Service) RemoveMember(ctx context.Context, orgID, callerID string, callerRole httpx.Role, teamID, userID string) error {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		sc, err := s.lockForMembers(ctx, tx, orgID, callerID, callerRole, teamID, userID)
		if err != nil {
			return err
		}
		userTeams, err := s.store.UserTeams(ctx, tx, orgID, userID)
		if err != nil {
			return err
		}
		if !contains(userTeams, teamID) {
			return apperr.NotFoundf("team member")
		}
		if !sc.Leads(&teamID) {
			return apperr.ForbiddenErr()
		}
		if !mayRemove(sc, len(userTeams)) {
			return apperr.ForbiddenErr()
		}
		return s.store.RemoveMember(ctx, tx, orgID, teamID, userID)
	})
}

// lockForMembers is the common start of a member change, in lock order: the shared tree
// lock (no team moves out of a lead's subtree mid-check), the team again under it (404 if
// deleted meanwhile), the target user's memberships row FOR UPDATE (404 when userID is not
// an org member; skipped when userID is empty), then the caller's scope. Two changes to one
// user's teams queue on that row, so the first-team and last-team counts are never stale.
func (s *Service) lockForMembers(ctx context.Context, tx pgx.Tx, orgID, callerID string, callerRole httpx.Role, teamID, userID string) (Scope, error) {
	if err := s.store.LockTreeShared(ctx, tx, orgID); err != nil {
		return Scope{}, err
	}
	if _, err := s.team(ctx, tx, orgID, teamID); err != nil {
		return Scope{}, err
	}
	if userID != "" {
		if !ids.Plausible(userID) {
			return Scope{}, apperr.NotFoundf("user")
		}
		if err := s.store.LockOrgMember(ctx, tx, orgID, userID); errors.Is(err, errNoRows) {
			return Scope{}, apperr.NotFoundf("user")
		} else if err != nil {
			return Scope{}, err
		}
	}
	return s.ScopeFor(ctx, tx, orgID, callerID, callerRole)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
