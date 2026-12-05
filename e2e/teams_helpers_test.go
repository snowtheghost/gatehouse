package e2e

// Helpers for the teams tests (Addendum A, piece T1). Prefixed "tm" so they never clash
// with other pieces' helpers in this package.

import (
	"strings"
	"testing"
)

func tmPath(org evOrg, tail ...string) string {
	return "/api/orgs/" + org.ID + "/teams" + strings.Join(append([]string{""}, tail...), "/")
}

// tmCreate POSTs a team; parent "" sends no parent_team_id.
func tmCreate(t *testing.T, base, token string, org evOrg, name, parent string) resp {
	t.Helper()
	b := map[string]any{"name": name}
	if parent != "" {
		b["parent_team_id"] = parent
	}
	return do(t, "POST", base+tmPath(org), token, b)
}

// tmTeam creates a team and returns its id.
func tmTeam(t *testing.T, base, token string, org evOrg, name, parent string) string {
	t.Helper()
	r := tmCreate(t, base, token, org, name, parent)
	if r.Status != 201 {
		t.Fatalf("create team %q: %d %s", name, r.Status, r.Body)
	}
	return r.json(t)["team"].(map[string]any)["id"].(string)
}

func tmJoin(t *testing.T, base, token string, org evOrg, teamID, userID, role string) resp {
	t.Helper()
	return do(t, "POST", base+tmPath(org, teamID, "members"), token, map[string]any{"user_id": userID, "role": role})
}

func tmMustJoin(t *testing.T, base, token string, org evOrg, teamID, userID, role string) {
	t.Helper()
	if r := tmJoin(t, base, token, org, teamID, userID, role); r.Status != 201 {
		t.Fatalf("join %s as %s: %d %s", teamID, role, r.Status, r.Body)
	}
}

func tmLeave(t *testing.T, base, token string, org evOrg, teamID, userID string) resp {
	t.Helper()
	return do(t, "DELETE", base+tmPath(org, teamID, "members", userID), token, nil)
}

// tmStaff registers a user and adds them to the org as staff.
func tmStaff(t *testing.T, base string, owner evUser, org evOrg) evUser {
	t.Helper()
	u := evNewUser(t, base)
	evAddMember(t, base, owner, org, u, "staff")
	return u
}

// tmParents is team id -> parent_team_id ("" for a root) for every team of the org.
func tmParents(t *testing.T, base, token string, org evOrg) map[string]string {
	t.Helper()
	list, _ := evItems(t, base, tmPath(org)+"?limit=100", token)
	out := map[string]string{}
	for _, x := range list {
		p, _ := x["parent_team_id"].(string)
		out[x["id"].(string)] = p
	}
	return out
}

// tmMemberIDs is user id -> role for the team's members.
func tmMemberIDs(t *testing.T, base, token string, org evOrg, teamID string) map[string]string {
	t.Helper()
	list, _ := evItems(t, base, tmPath(org, teamID, "members")+"?limit=100", token)
	out := map[string]string{}
	for _, m := range list {
		out[m["user"].(map[string]any)["id"].(string)] = m["role"].(string)
	}
	return out
}

// tmTree is the tree most tests use, built by the owner:
//
//	Toronto (root) > Music, Sports        Montreal (root)
//
// leadTor leads Toronto, leadMus leads Music, memMus is a member of Music, memSpo a member
// of Sports, free is org staff in no team.
type tmTree struct {
	owner                                  evUser
	org                                    evOrg
	tor, mus, spo, mtl                     string
	leadTor, leadMus, memMus, memSpo, free evUser
}

func tmNewTree(t *testing.T, base string) tmTree {
	t.Helper()
	owner, org := evSetup(t, base)
	w := tmTree{owner: owner, org: org}
	w.tor = tmTeam(t, base, owner.Token, org, "Toronto", "")
	w.mus = tmTeam(t, base, owner.Token, org, "Music", w.tor)
	w.spo = tmTeam(t, base, owner.Token, org, "Sports", w.tor)
	w.mtl = tmTeam(t, base, owner.Token, org, "Montreal", "")
	w.leadTor, w.leadMus = tmStaff(t, base, owner, org), tmStaff(t, base, owner, org)
	w.memMus, w.memSpo, w.free = tmStaff(t, base, owner, org), tmStaff(t, base, owner, org), tmStaff(t, base, owner, org)
	tmMustJoin(t, base, owner.Token, org, w.tor, w.leadTor.ID, "lead")
	tmMustJoin(t, base, owner.Token, org, w.mus, w.leadMus.ID, "lead")
	tmMustJoin(t, base, owner.Token, org, w.mus, w.memMus.ID, "member")
	tmMustJoin(t, base, owner.Token, org, w.spo, w.memSpo.ID, "member")
	return w
}

// tmSetEventTeam puts an event in a team directly in the database: setting team_id through
// the event routes is piece T2.
func tmSetEventTeam(t *testing.T, eventID, teamID string) {
	t.Helper()
	evSQL(t, `UPDATE events SET team_id = $1 WHERE id = $2`, teamID, eventID)
}
