package e2e

import (
	"fmt"
	"slices"
	"testing"
)

// Addendum A races (T27 and the first/last-team rule). Each was seen red with its lock
// taken out: see the T1 PR.

// Two moves at once must not build a cycle: A under B and B under A, fired together.
// Guard: the org's exclusive tree lock, taken before the tree is read.
func TestTwoMovesAtOnceNeverMakeACycle(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	for round := 0; round < 15; round++ {
		a := tmTeam(t, base, owner.Token, org, "A", "")
		b := tmTeam(t, base, owner.Token, org, "B", "")
		pairs := [][2]string{{a, b}, {b, a}}
		res := parallel(2, func(i int) resp {
			return do(t, "PATCH", base+tmPath(org, pairs[i][0]), owner.Token, map[string]any{"parent_team_id": pairs[i][1]})
		})
		got := []int{res[0].Status, res[1].Status}
		slices.Sort(got)
		if fmt.Sprint(got) != "[200 400]" {
			t.Fatalf("round %d: statuses %v, want one 200 and one 400 team_cycle", round, got)
		}
		for _, r := range res {
			if r.Status == 400 && r.errCode(t) != "team_cycle" {
				t.Fatalf("round %d: %s", round, r.Body)
			}
		}
		if p := tmParents(t, base, owner.Token, org); p[a] == b && p[b] == a {
			t.Fatalf("round %d: cycle stored", round)
		}
	}
}

// A user in two teams of a lead's subtree; two removals by that lead at once. Only an
// owner may take a user out of their last team, so exactly one of the two may succeed.
// Guard: the user's memberships row, locked FOR UPDATE before their teams are counted.
func TestTwoLeadRemovalsNeverEmptyAUsersTeams(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	root := tmTeam(t, base, owner.Token, org, "Root", "")
	a := tmTeam(t, base, owner.Token, org, "A", root)
	b := tmTeam(t, base, owner.Token, org, "B", root)
	lead := tmStaff(t, base, owner, org)
	tmMustJoin(t, base, owner.Token, org, root, lead.ID, "lead")
	for round := 0; round < 15; round++ {
		u := tmStaff(t, base, owner, org)
		tmMustJoin(t, base, owner.Token, org, a, u.ID, "member")
		tmMustJoin(t, base, owner.Token, org, b, u.ID, "member")
		teams := []string{a, b}
		res := parallel(2, func(i int) resp { return tmLeave(t, base, lead.Token, org, teams[i], u.ID) })
		got := []int{res[0].Status, res[1].Status}
		slices.Sort(got)
		if fmt.Sprint(got) != "[204 403]" {
			t.Fatalf("round %d: statuses %v, want one 204 and one 403", round, got)
		}
		in := 0
		for _, team := range teams {
			if _, ok := tmMemberIDs(t, base, owner.Token, org, team)[u.ID]; ok {
				in++
			}
		}
		if in != 1 {
			t.Fatalf("round %d: user is in %d teams, want 1", round, in)
		}
	}
}

// 30 adds of one user to one team at once: exactly one 201, the rest 409 already_member.
// Guard: the team_members primary key (and the memberships row lock that queues them).
func TestThirtyConcurrentAddsOfOneUser(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	team := tmTeam(t, base, owner.Token, org, "T", "")
	u := tmStaff(t, base, owner, org)
	res := parallel(30, func(i int) resp {
		role := []string{"member", "lead"}[i%2]
		return tmJoin(t, base, owner.Token, org, team, u.ID, role)
	})
	created := 0
	for _, r := range res {
		switch {
		case r.Status == 201:
			created++
		case r.Status == 409 && r.errCode(t) == "already_member":
		default:
			t.Fatalf("status %d: %s", r.Status, r.Body)
		}
	}
	if created != 1 || len(tmMemberIDs(t, base, owner.Token, org, team)) != 1 {
		t.Fatalf("%d created, want 1", created)
	}
}

// A DELETE of a team racing child teams being created under it: either the delete wins
// (204, every create 404) or a create wins (201, the delete 409 team_not_empty, every
// create 201). Never a 500, never a child left under a deleted parent.
// Guard: the exclusive tree lock on both sides, then the team row FOR UPDATE on delete.
func TestDeleteTeamRacingAChildCreate(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	for round := 0; round < 15; round++ {
		parent := tmTeam(t, base, owner.Token, org, "P", "")
		res := parallel(6, func(i int) resp {
			if i == 0 {
				return do(t, "DELETE", base+tmPath(org, parent), owner.Token, nil)
			}
			return tmCreate(t, base, owner.Token, org, "Child", parent)
		})
		del, want := res[0].Status, 0
		switch del {
		case 204:
			want = 404
		case 409:
			want = 201
		default:
			t.Fatalf("round %d: delete %d %s", round, del, res[0].Body)
		}
		for _, r := range res[1:] {
			if r.Status != want {
				t.Fatalf("round %d: delete %d but a create got %d: %s", round, del, r.Status, r.Body)
			}
		}
		tree := tmParents(t, base, owner.Token, org)
		for id, p := range tree {
			if _, ok := tree[p]; p != "" && !ok {
				t.Fatalf("round %d: team %s under a deleted parent", round, id)
			}
		}
	}
}
