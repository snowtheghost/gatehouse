// Package teams is Addendum A's team tree inside an org: the team and team member routes,
// their rules, and Scope, the one per-request answer to "which events does this member
// cover, and which do they lead" that every other domain uses.
//
// Dependencies point inward: teams imports no other domain that renders events
// (events, orders, payments, webhooks import teams, never the other way).
package teams

import (
	"strings"
	"unicode/utf8"

	"github.com/snowtheghost/gatehouse/internal/identity"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
)

// Team is the public team object.
type Team struct {
	Seq          int64      `json:"-"`
	ID           string     `json:"id"`
	OrgID        string     `json:"org_id"`
	Name         string     `json:"name"`
	ParentTeamID *string    `json:"parent_team_id"`
	CreatedAt    clock.Time `json:"created_at"`
}

// Member is an item of GET /teams/{teamId}/members: {user, role}, the same user shape as
// the org members list.
type Member struct {
	Seq  int64         `json:"-"`
	User identity.User `json:"user"`
	Role string        `json:"role"`
}

// Added is the body of 201 from POST /teams/{teamId}/members.
type Added struct {
	TeamID string        `json:"team_id"`
	User   identity.User `json:"user"`
	Role   string        `json:"role"`
}

// Team member roles.
const (
	Lead       = "lead"
	MemberRole = "member"
)

// The error codes Addendum A adds (already_member is the base spec's).
const (
	CodeTooDeep  = "team_too_deep"
	CodeCycle    = "team_cycle"
	CodeNotEmpty = "team_not_empty"
)

const (
	// MaxDepth is the deepest level a team may sit at; a root team is level 1.
	MaxDepth = 5
	// MaxNameChars matches the base code's rule for org names: 1 to 200 characters after trimming.
	MaxNameChars = 200
)

// idPrefix is the human-readable prefix of team ids (ids.New adds 128 random bits).
const idPrefix = "team"

// NewName trims a team name and checks it is 1 to 200 characters.
func NewName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n < 1 || n > MaxNameChars {
		return "", apperr.Invalid("name must be 1 to %d characters", MaxNameChars)
	}
	return name, nil
}

// ParseRole accepts exactly "lead" or "member".
func ParseRole(s string) (string, error) {
	if s == Lead || s == MemberRole {
		return s, nil
	}
	return "", apperr.Invalid("role must be lead or member")
}

// Tree is an org's team tree, read under the tree lock: team id -> parent id ("" for a root).
type Tree map[string]string

// depth is the level of id: 1 for a root. The loop bound only guards against a corrupt tree.
func (t Tree) depth(id string) int {
	d := 1
	for p := t[id]; p != "" && d <= len(t); p = t[p] {
		d++
	}
	return d
}

// inSubtree reports whether id is root or one of root's descendants.
func (t Tree) inSubtree(id, root string) bool {
	for n, i := id, 0; n != "" && i <= len(t); n, i = t[n], i+1 {
		if n == root {
			return true
		}
	}
	return false
}

// height is the number of levels in id's subtree, counting id itself (1 for a leaf).
func (t Tree) height(id string) int {
	h := 1
	for n := range t {
		if t.inSubtree(n, id) {
			h = max(h, t.depth(n)-t.depth(id)+1)
		}
	}
	return h
}

// CheckCreate applies the depth rule to a new team under parentID ("" for a root team).
func CheckCreate(t Tree, parentID string) error {
	if parentID != "" && t.depth(parentID)+1 > MaxDepth {
		return tooDeep()
	}
	return nil
}

// CheckMove applies the cycle and depth rules to moving id under parentID ("" for root):
// the parent may not be the team or one of its descendants, and no team of the moved
// subtree may end up below level 5.
func CheckMove(t Tree, id, parentID string) error {
	if parentID == "" {
		return nil // a root can't be in a cycle, and the subtree only gets shallower or stays
	}
	if t.inSubtree(parentID, id) {
		return apperr.New(CodeCycle, "a team cannot be moved under itself or one of its descendants")
	}
	if t.depth(parentID)+t.height(id) > MaxDepth {
		return tooDeep()
	}
	return nil
}

func tooDeep() error {
	return apperr.New(CodeTooDeep, "teams nest at most %d levels deep", MaxDepth)
}

// Scope is what one org member covers and leads in one org (Addendum A, "Words used
// below"). It is THE shared access rule for events under teams: load it once per request
// with (*Service).ScopeFor and never compute coverage any other way.
//
//   - Owner: covers and leads every event, including events with no team (no query).
//   - Staff in no team: covers every event (rule 3), leads nothing.
//   - Staff in teams: covers events with no team and events whose team is in the subtree
//     of any team they belong to; leads events whose team is in the subtree of a team
//     where they are lead. Nobody but an owner leads an event with no team.
//
// How T2 (events) and T3 (money) call it:
//
//	sc, err := teamsSvc.ScopeFor(ctx, tx, c.OrgID, c.Caller.UserID, c.Role)
//
//	// one event, or anything inside one: 404 not_found when not covered (rule 8)
//	if !sc.Covers(ev.TeamID) { return apperr.NotFoundf("event") }
//	// lead powers (refunds): 403 forbidden when covered but not led (D15)
//	if !sc.Leads(ev.TeamID) { return apperr.ForbiddenErr() }
//	// ledger and webhook routes: 403 forbidden for staff who lead nothing (D16)
//	if !sc.LeadsAny() { return apperr.ForbiddenErr() }
//	// create with team_id: covered team or no team (D13: 403 otherwise)
//	if !sc.Covers(teamID) { return apperr.ForbiddenErr() }
//	// move an event: owner, or lead of the current AND the new team (Leads(nil) is false
//	// for staff, so "leads can't move to no team" and D14 come out of the same call)
//	if !(sc.Leads(ev.TeamID) && sc.Leads(newTeamID)) { return apperr.ForbiddenErr() }
//
//	// lists: one SQL filter, the flag and the id set passed as parameters, never string-built
//	//   covered: ... AND ($2 OR e.team_id IS NULL OR e.team_id = ANY($3))  args sc.All(), sc.CoveredIDs()
//	//   led:     ... AND ($2 OR e.team_id = ANY($3))                       args sc.LeadsAll(), sc.LedIDs()
//
// A team_id that is not a team of the org is 404 (load it with (*Service).Team first). An
// event inserted or moved into a team that a concurrent DELETE removes fails the events
// team foreign key (SQLSTATE 23503): map that to 404 not_found.
type Scope struct {
	owner   bool
	covered map[string]bool // team ids; empty for an owner and for staff in no team
	led     map[string]bool
}

// ScopeRow is one team of the union of a staff member's subtrees: Leads when it is in the
// subtree of a team where they are lead.
type ScopeRow struct {
	TeamID string
	Leads  bool
}

// OwnerScope is an org owner's scope.
func OwnerScope() Scope { return Scope{owner: true} }

// StaffScope builds a staff member's scope from the union of their subtrees.
func StaffScope(rows []ScopeRow) Scope {
	s := Scope{covered: map[string]bool{}, led: map[string]bool{}}
	for _, r := range rows {
		s.covered[r.TeamID] = true
		if r.Leads {
			s.led[r.TeamID] = true
		}
	}
	return s
}

// All reports whether the member covers every event of the org: an owner, or staff in no team.
func (s Scope) All() bool { return s.owner || len(s.covered) == 0 }

// LeadsAll reports whether the member leads every event of the org: owners only.
func (s Scope) LeadsAll() bool { return s.owner }

// Covers reports whether the member covers an event whose team is teamID (nil: no team).
func (s Scope) Covers(teamID *string) bool {
	return s.All() || teamID == nil || s.covered[*teamID]
}

// Leads reports whether the member leads an event whose team is teamID (nil: no team,
// which only an owner leads). For a team id it also answers "does the member lead this
// team", which is the right to manage it.
func (s Scope) Leads(teamID *string) bool {
	return s.owner || teamID != nil && s.led[*teamID]
}

// LeadsAny reports whether the member leads at least one team (always true for an owner).
func (s Scope) LeadsAny() bool { return s.owner || len(s.led) > 0 }

// CoveredIDs is the covered team set for SQL filters; use it only when All() is false.
func (s Scope) CoveredIDs() []string { return keys(s.covered) }

// LedIDs is the led team set for SQL filters; use it only when LeadsAll() is false.
func (s Scope) LedIDs() []string { return keys(s.led) }

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m)) // never nil: pgx sends an empty array, not NULL
	for k := range m {
		out = append(out, k)
	}
	return out
}

// mayCreate: owners create root teams; the lead of a team or of any of its ancestors
// creates child teams under it.
func mayCreate(s Scope, parentID *string) bool {
	if parentID == nil {
		return s.owner
	}
	return s.Leads(parentID)
}

// mayAdd is the lead's limit on adding: an owner adds anyone; a lead adds only users already
// in a team they lead (which also makes "only an owner adds a user to their first team").
// userTeams are the target user's current teams.
func mayAdd(s Scope, userTeams []string) bool {
	if s.owner {
		return true
	}
	for _, id := range userTeams {
		if s.led[id] {
			return true
		}
	}
	return false
}

// mayRemove is the last-team rule: only an owner removes a user from their last team.
// userTeamCount counts the target user's teams, the one being left included.
func mayRemove(s Scope, userTeamCount int) bool { return s.owner || userTeamCount > 1 }
