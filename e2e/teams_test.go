package e2e

import (
	"slices"
	"strings"
	"testing"
)

// Addendum A, piece T1: the team routes, "Managing teams" and "Constraints".

// "POST /api/orgs/{orgId}/teams ... 201 {team}"; "GET ... 200 paginated list of teams,
// each with id, name and parent_team_id".
func TestTeamCreateListAndShape(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	r := tmCreate(t, base, owner.Token, org, "  Toronto  ", "")
	if r.Status != 201 {
		t.Fatalf("create: %d %s", r.Status, r.Body)
	}
	body := r.json(t)
	root, ok := body["team"].(map[string]any)
	if !ok || len(body) != 1 {
		t.Fatalf("want {team}: %s", r.Body)
	}
	var keys []string
	for k := range root {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if strings.Join(keys, ",") != "created_at,id,name,org_id,parent_team_id" {
		t.Fatalf("team keys %v", keys)
	}
	if root["name"] != "Toronto" || root["parent_team_id"] != nil || root["org_id"] != org.ID || !utcMillis.MatchString(root["created_at"].(string)) {
		t.Fatalf("root %v", root)
	}
	rootID := root["id"].(string)
	child := tmTeam(t, base, owner.Token, org, "Music", rootID)
	r = do(t, "POST", base+tmPath(org), owner.Token, map[string]any{"name": "Montreal", "parent_team_id": nil})
	if r.Status != 201 || r.json(t)["team"].(map[string]any)["parent_team_id"] != nil {
		t.Fatalf("explicit null parent: %d %s", r.Status, r.Body)
	}
	mtl := r.json(t)["team"].(map[string]any)["id"].(string)

	staff := tmStaff(t, base, owner, org)
	for _, tok := range []string{owner.Token, staff.Token} { // any org member (D18)
		list, next := evItems(t, base, tmPath(org), tok)
		if !slices.Equal(evIDs(list), []string{rootID, child, mtl}) || next != nil {
			t.Fatalf("list %v next %v", evIDs(list), next)
		}
		if list[1]["parent_team_id"] != rootID || list[1]["name"] != "Music" {
			t.Fatalf("child item %v", list[1])
		}
	}
	page, next := evItems(t, base, tmPath(org)+"?limit=2", owner.Token)
	cur, ok := next.(string)
	if len(page) != 2 || !ok {
		t.Fatalf("page 1: %d items, next %v", len(page), next)
	}
	rest, next := evItems(t, base, tmPath(org)+"?limit=2&cursor="+cur, owner.Token)
	if !slices.Equal(evIDs(rest), []string{mtl}) || next != nil {
		t.Fatalf("page 2 %v %v", evIDs(rest), next)
	}
	expectErr(t, do(t, "GET", base+tmPath(org)+"?limit=0", owner.Token, nil), 400, "validation_error")
	expectErr(t, do(t, "GET", base+tmPath(org)+"?cursor=nope", owner.Token, nil), 400, "validation_error")
}

// Name: 1 to 200 characters after trimming (the base code's rule for org names).
// D19: a parent_team_id that is not a team of this org is 404. Order 404, 403, 400.
func TestTeamCreateValidationAndOrder(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	for _, b := range []any{map[string]any{}, map[string]any{"name": ""}, map[string]any{"name": "   "},
		map[string]any{"name": strings.Repeat("x", 201)}, map[string]any{"name": 5},
		map[string]any{"name": "x", "parent_team_id": 5}, map[string]any{"name": "x", "extra": 1}, "not json"} {
		expectErr(t, do(t, "POST", base+tmPath(org), owner.Token, b), 400, "validation_error")
	}
	if r := tmCreate(t, base, owner.Token, org, strings.Repeat("é", 200), ""); r.Status != 201 {
		t.Fatalf("200 characters: %d %s", r.Status, r.Body)
	}
	expectErr(t, tmCreate(t, base, owner.Token, org, "x", "team_nope"), 404, "not_found")
	expectErr(t, tmCreate(t, base, owner.Token, org, "x", "Not An Id!"), 404, "not_found")
	owner2, org2 := evSetup(t, base)
	foreign := tmTeam(t, base, owner2.Token, org2, "Theirs", "")
	expectErr(t, tmCreate(t, base, owner.Token, org, "x", foreign), 404, "not_found")

	staff := tmStaff(t, base, owner, org)
	expectErr(t, tmCreate(t, base, staff.Token, org, "x", "team_nope"), 404, "not_found") // 404 before 403
	expectErr(t, tmCreate(t, base, staff.Token, org, "", ""), 403, "forbidden")           // 403 before 400
}

func TestTeamRoutesAuthAndTenancy(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	team := tmTeam(t, base, owner.Token, org, "T", "")
	stranger := evNewUser(t, base)
	owner2, org2 := evSetup(t, base)
	routes := []struct {
		method, path string
		body         any
	}{
		{"POST", tmPath(org), map[string]any{"name": "x"}},
		{"GET", tmPath(org), nil},
		{"PATCH", tmPath(org, team), map[string]any{"name": "y"}},
		{"DELETE", tmPath(org, team), nil},
		{"GET", tmPath(org, team, "members"), nil},
		{"POST", tmPath(org, team, "members"), map[string]any{"user_id": owner.ID, "role": "member"}},
		{"DELETE", tmPath(org, team, "members", owner.ID), nil},
	}
	for _, rt := range routes {
		expectErr(t, do(t, rt.method, base+rt.path, "", rt.body), 401, "unauthenticated")
		expectErr(t, do(t, rt.method, base+rt.path, stranger.Token, rt.body), 404, "not_found")
		expectErr(t, do(t, rt.method, base+rt.path, owner2.Token, rt.body), 404, "not_found")
		// the same team id under the other owner's own org: still 404
		other := strings.Replace(rt.path, org.ID, org2.ID, 1)
		if strings.Contains(rt.path, team) {
			expectErr(t, do(t, rt.method, base+other, owner2.Token, rt.body), 404, "not_found")
		}
	}
	if list, _ := evItems(t, base, tmPath(org), owner.Token); len(list) != 1 || list[0]["name"] != "T" {
		t.Fatalf("untouched: %v", list)
	}
}

// "Only org owners can create root teams. The lead of a team, or of any of its ancestors,
// can create child teams under it." "Staff without the right to manage a team get 403."
func TestWhoCanCreateTeams(t *testing.T) {
	base := baseURL(t)
	w := tmNewTree(t, base)
	for _, u := range []evUser{w.free, w.memMus, w.leadTor, w.leadMus} {
		expectErr(t, tmCreate(t, base, u.Token, w.org, "Root", ""), 403, "forbidden")
	}
	for _, c := range []struct {
		who    evUser
		parent string
	}{{w.leadTor, w.tor}, {w.leadTor, w.mus}, {w.leadMus, w.mus}} {
		if r := tmCreate(t, base, c.who.Token, w.org, "Child", c.parent); r.Status != 201 {
			t.Fatalf("lead creating under %s: %d %s", c.parent, r.Status, r.Body)
		}
	}
	for _, c := range []struct {
		who    evUser
		parent string
	}{{w.leadMus, w.tor}, {w.leadMus, w.spo}, {w.leadTor, w.mtl}, {w.memMus, w.mus}, {w.free, w.mus}} {
		expectErr(t, tmCreate(t, base, c.who.Token, w.org, "x", c.parent), 403, "forbidden")
	}
	if r := tmCreate(t, base, w.owner.Token, w.org, "Owner child", w.spo); r.Status != 201 {
		t.Fatalf("owner child: %d %s", r.Status, r.Body)
	}
}

// "PATCH ... Org owner ... name, parent_team_id (either, or both) ... 200 {team}".
// Absent keys stay as they are; "parent_team_id": null makes the team a root (Wren 1:11).
func TestPatchTeam(t *testing.T) {
	base := baseURL(t)
	w := tmNewTree(t, base)
	path := base + tmPath(w.org, w.mus)
	for _, u := range []evUser{w.free, w.memMus, w.leadMus, w.leadTor} {
		expectErr(t, do(t, "PATCH", path, u.Token, map[string]any{"name": "R"}), 403, "forbidden")
		expectErr(t, do(t, "PATCH", base+tmPath(w.org, "team_nope"), u.Token, map[string]any{"name": "R"}), 404, "not_found")
	}
	r := do(t, "PATCH", path, w.owner.Token, map[string]any{"name": "  Jazz "})
	if r.Status != 200 {
		t.Fatalf("rename: %d %s", r.Status, r.Body)
	}
	team := r.json(t)["team"].(map[string]any)
	if team["name"] != "Jazz" || team["parent_team_id"] != w.tor || team["id"] != w.mus {
		t.Fatalf("rename keeps the parent: %v", team)
	}
	for _, b := range []any{map[string]any{}, map[string]any{"name": ""}, map[string]any{"name": nil},
		map[string]any{"name": 5}, map[string]any{"parent_team_id": 5}, map[string]any{"title": "x"}} {
		expectErr(t, do(t, "PATCH", path, w.owner.Token, b), 400, "validation_error")
	}
	expectErr(t, do(t, "PATCH", path, w.owner.Token, map[string]any{"parent_team_id": "team_nope"}), 404, "not_found")
	expectErr(t, do(t, "PATCH", path, w.owner.Token, map[string]any{"parent_team_id": "team_nope", "name": ""}), 404, "not_found")

	r = do(t, "PATCH", path, w.owner.Token, map[string]any{"parent_team_id": w.mtl})
	if r.Status != 200 || r.json(t)["team"].(map[string]any)["parent_team_id"] != w.mtl || r.json(t)["team"].(map[string]any)["name"] != "Jazz" {
		t.Fatalf("move keeps the name: %d %s", r.Status, r.Body)
	}
	r = do(t, "PATCH", path, w.owner.Token, map[string]any{"parent_team_id": nil, "name": "Music"})
	if r.Status != 200 || r.json(t)["team"].(map[string]any)["parent_team_id"] != nil {
		t.Fatalf("to a root: %d %s", r.Status, r.Body)
	}
	if p := tmParents(t, base, w.owner.Token, w.org); p[w.mus] != "" || p[w.spo] != w.tor {
		t.Fatalf("tree %v", p)
	}
}

// "A root team is level 1. Teams nest up to 5 levels deep. Creating or moving a team so
// that any team would be deeper returns 400 team_too_deep."
func TestTeamDepthLimit(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	chain := []string{tmTeam(t, base, owner.Token, org, "L1", "")}
	for i := 2; i <= 5; i++ {
		chain = append(chain, tmTeam(t, base, owner.Token, org, "L", chain[len(chain)-1]))
	}
	expectErr(t, tmCreate(t, base, owner.Token, org, "L6", chain[4]), 400, "team_too_deep")
	a := tmTeam(t, base, owner.Token, org, "A", "")
	b := tmTeam(t, base, owner.Token, org, "B", a)
	patch := func(id, parent string) resp {
		return do(t, "PATCH", base+tmPath(org, id), owner.Token, map[string]any{"parent_team_id": parent})
	}
	expectErr(t, patch(a, chain[3]), 400, "team_too_deep") // B would be level 6
	expectErr(t, patch(a, chain[4]), 400, "team_too_deep")
	expectErr(t, patch(b, chain[4]), 400, "team_too_deep") // a leaf at level 6
	if r := patch(a, chain[2]); r.Status != 200 {          // A at 4, B at exactly 5
		t.Fatalf("A to level 4: %d %s", r.Status, r.Body)
	}
	expectErr(t, tmCreate(t, base, owner.Token, org, "under B", b), 400, "team_too_deep")
	if r := tmCreate(t, base, owner.Token, org, "beside B", a); r.Status != 201 {
		t.Fatalf("level 5 beside B: %d %s", r.Status, r.Body)
	}
	if got := len(tmParents(t, base, owner.Token, org)); got != 8 {
		t.Fatalf("%d teams, want 8: the refusals created nothing", got)
	}
}

// "Setting a parent that is the team itself or one of its descendants returns 400 team_cycle."
func TestTeamCycles(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	a := tmTeam(t, base, owner.Token, org, "A", "")
	b := tmTeam(t, base, owner.Token, org, "B", a)
	c := tmTeam(t, base, owner.Token, org, "C", b)
	for _, m := range [][2]string{{a, a}, {a, b}, {a, c}, {b, c}, {c, c}} {
		expectErr(t, do(t, "PATCH", base+tmPath(org, m[0]), owner.Token, map[string]any{"parent_team_id": m[1]}), 400, "team_cycle")
	}
	want := map[string]string{a: "", b: a, c: b}
	if got := tmParents(t, base, owner.Token, org); len(got) != 3 || got[a] != want[a] || got[b] != want[b] || got[c] != want[c] {
		t.Fatalf("tree changed: %v", got)
	}
}

// "DELETE ... Org owner ... 204"; "Deleting a team with child teams or events returns 409
// team_not_empty"; "Deleting a team removes its memberships."
func TestDeleteTeam(t *testing.T) {
	base := baseURL(t)
	w := tmNewTree(t, base)
	for _, u := range []evUser{w.free, w.memMus, w.leadMus, w.leadTor} {
		expectErr(t, do(t, "DELETE", base+tmPath(w.org, w.mus), u.Token, nil), 403, "forbidden")
		expectErr(t, do(t, "DELETE", base+tmPath(w.org, "team_nope"), u.Token, nil), 404, "not_found")
	}
	expectErr(t, do(t, "DELETE", base+tmPath(w.org, w.tor), w.owner.Token, nil), 409, "team_not_empty")
	r := do(t, "DELETE", base+tmPath(w.org, w.mus), w.owner.Token, nil)
	if r.Status != 204 || len(r.Body) != 0 {
		t.Fatalf("delete: %d %q", r.Status, r.Body)
	}
	expectErr(t, do(t, "DELETE", base+tmPath(w.org, w.mus), w.owner.Token, nil), 404, "not_found")
	expectErr(t, do(t, "GET", base+tmPath(w.org, w.mus, "members"), w.owner.Token, nil), 404, "not_found")
	if _, ok := tmParents(t, base, w.owner.Token, w.org)[w.mus]; ok {
		t.Fatal("deleted team still listed")
	}
	// its memberships went with it: memMus is in no team again, so the owner alone can
	// put them in one (a lead gets 403 for a first team)
	expectErr(t, tmJoin(t, base, w.leadTor.Token, w.org, w.spo, w.memMus.ID, "member"), 403, "forbidden")
	tmMustJoin(t, base, w.owner.Token, w.org, w.spo, w.memMus.ID, "member")
}

// D17: a cancelled event still counts. Events get a team through T2's routes; here the
// database sets it.
func TestDeleteTeamWithEventsIs409(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	live := tmTeam(t, base, owner.Token, org, "Live", "")
	gone := tmTeam(t, base, owner.Token, org, "Gone", "")
	e1 := evCreateEvent(t, base, owner.Token, org, nil)["id"].(string)
	e2 := evCreateEvent(t, base, owner.Token, org, nil)["id"].(string)
	tmSetEventTeam(t, e1, live)
	tmSetEventTeam(t, e2, gone)
	if r := do(t, "POST", base+evPath(org, e2, "cancel"), owner.Token, nil); r.Status != 200 {
		t.Fatalf("cancel: %d %s", r.Status, r.Body)
	}
	expectErr(t, do(t, "DELETE", base+tmPath(org, live), owner.Token, nil), 409, "team_not_empty")
	expectErr(t, do(t, "DELETE", base+tmPath(org, gone), owner.Token, nil), 409, "team_not_empty")
}

// "Events gain an optional team_id ... returned on every event object. A null team_id
// means the event belongs to no team."
func TestEventObjectsCarryTeamID(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	ev := evCreateEvent(t, base, owner.Token, org, nil)
	id := ev["id"].(string)
	if v, ok := ev["team_id"]; !ok || v != nil {
		t.Fatalf("create: team_id %v present %v", v, ok)
	}
	evCreateTT(t, base, owner.Token, org, id, nil)
	pub := evPublish(t, base, owner.Token, org, id)
	if v, ok := pub["team_id"]; !ok || v != nil {
		t.Fatalf("publish: %v", pub)
	}
	for _, path := range []string{evPath(org, id), "/api/events/" + id} {
		r := do(t, "GET", base+path, owner.Token, nil)
		if v, ok := r.json(t)["event"].(map[string]any)["team_id"]; r.Status != 200 || !ok || v != nil {
			t.Fatalf("GET %s: %d %s", path, r.Status, r.Body)
		}
	}
	list, _ := evItems(t, base, evPath(org), owner.Token)
	if v, ok := list[0]["team_id"]; !ok || v != nil {
		t.Fatalf("list: %v", list[0])
	}
}

func TestEventObjectsCarryTheirTeam(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	team := tmTeam(t, base, owner.Token, org, "T", "")
	id := evCreateEvent(t, base, owner.Token, org, nil)["id"].(string)
	tmSetEventTeam(t, id, team)
	if r := do(t, "GET", base+evPath(org, id), owner.Token, nil); r.json(t)["event"].(map[string]any)["team_id"] != team {
		t.Fatalf("GET: %s", r.Body)
	}
	if list, _ := evItems(t, base, evPath(org), owner.Token); list[0]["team_id"] != team {
		t.Fatalf("list: %v", list[0])
	}
}

// "GET .../members ... Any org member ... paginated list of {user, role}";
// "POST .../members ... 201 {team_id, user, role}".
func TestTeamMembersAddListAndShape(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	team := tmTeam(t, base, owner.Token, org, "T", "")
	u := tmStaff(t, base, owner, org)
	r := tmJoin(t, base, owner.Token, org, team, u.ID, "lead")
	if r.Status != 201 {
		t.Fatalf("join: %d %s", r.Status, r.Body)
	}
	j := r.json(t)
	user, _ := j["user"].(map[string]any)
	if len(j) != 3 || j["team_id"] != team || j["role"] != "lead" || user["id"] != u.ID || user["email"] != u.Email {
		t.Fatalf("body %s", r.Body)
	}
	low := strings.ToLower(string(r.Body))
	if strings.Contains(low, "password") || strings.Contains(low, "token") {
		t.Fatalf("leaks: %s", r.Body)
	}
	other := tmStaff(t, base, owner, org) // in no team: still sees the list (D18)
	for _, tok := range []string{owner.Token, u.Token, other.Token} {
		list, next := evItems(t, base, tmPath(org, team, "members"), tok)
		if len(list) != 1 || len(list[0]) != 2 || list[0]["role"] != "lead" || next != nil {
			t.Fatalf("members %v", list)
		}
		lu := list[0]["user"].(map[string]any)
		if lu["id"] != u.ID || lu["email"] != u.Email || lu["name"] == nil || lu["created_at"] == nil || len(lu) != 4 {
			t.Fatalf("user shape %v", lu)
		}
	}
	tmMustJoin(t, base, owner.Token, org, team, other.ID, "member")
	page, next := evItems(t, base, tmPath(org, team, "members")+"?limit=1", owner.Token)
	cur, _ := next.(string)
	rest, next2 := evItems(t, base, tmPath(org, team, "members")+"?limit=1&cursor="+cur, owner.Token)
	if len(page) != 1 || cur == "" || len(rest) != 1 || next2 != nil ||
		rest[0]["user"].(map[string]any)["id"] != other.ID {
		t.Fatalf("pages %v %v", page, rest)
	}
	expectErr(t, do(t, "GET", base+tmPath(org, team, "members")+"?limit=0", owner.Token, nil), 400, "validation_error")
	expectErr(t, do(t, "GET", base+tmPath(org, "team_nope", "members"), owner.Token, nil), 404, "not_found")
}

// "A user must already be an org member to join a team. Otherwise 404." "Adding someone
// already in that team returns 409 already_member, whatever the role."
func TestTeamMemberAddRules(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	team := tmTeam(t, base, owner.Token, org, "T", "")
	u := tmStaff(t, base, owner, org)
	outsider := evNewUser(t, base)
	expectErr(t, tmJoin(t, base, owner.Token, org, team, outsider.ID, "member"), 404, "not_found")
	expectErr(t, tmJoin(t, base, owner.Token, org, team, outsider.ID, "boss"), 404, "not_found") // 404 before 400 (D12)
	expectErr(t, tmJoin(t, base, owner.Token, org, team, "usr_nope", "member"), 404, "not_found")
	for _, b := range []any{map[string]any{}, map[string]any{"user_id": u.ID}, map[string]any{"role": "member"},
		map[string]any{"user_id": u.ID, "role": "owner"}, map[string]any{"user_id": u.ID, "role": "staff"},
		map[string]any{"user_id": u.ID, "role": 1}, map[string]any{"user_id": 5, "role": "member"}} {
		expectErr(t, do(t, "POST", base+tmPath(org, team, "members"), owner.Token, b), 400, "validation_error")
	}
	tmMustJoin(t, base, owner.Token, org, team, u.ID, "member")
	expectErr(t, tmJoin(t, base, owner.Token, org, team, u.ID, "member"), 409, "already_member")
	expectErr(t, tmJoin(t, base, owner.Token, org, team, u.ID, "lead"), 409, "already_member")
	expectErr(t, tmJoin(t, base, owner.Token, org, team, u.ID, "boss"), 400, "validation_error") // 400 before 409
	second := tmTeam(t, base, owner.Token, org, "Second", "")
	tmMustJoin(t, base, owner.Token, org, second, u.ID, "lead") // several teams, one role in each
	if a, b := tmMemberIDs(t, base, owner.Token, org, team), tmMemberIDs(t, base, owner.Token, org, second); a[u.ID] != "member" || b[u.ID] != "lead" {
		t.Fatalf("roles %v %v", a, b)
	}
	tmMustJoin(t, base, owner.Token, org, team, owner.ID, "member") // owners can belong to teams
}

// "Removing someone who isn't in it returns 404."
func TestTeamMemberRemoveRules(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	team := tmTeam(t, base, owner.Token, org, "T", "")
	u := tmStaff(t, base, owner, org)
	expectErr(t, tmLeave(t, base, owner.Token, org, team, u.ID), 404, "not_found")
	expectErr(t, tmLeave(t, base, owner.Token, org, team, "usr_nope"), 404, "not_found")
	expectErr(t, tmLeave(t, base, owner.Token, org, team, evNewUser(t, base).ID), 404, "not_found")
	tmMustJoin(t, base, owner.Token, org, team, u.ID, "member")
	if r := tmLeave(t, base, owner.Token, org, team, u.ID); r.Status != 204 || len(r.Body) != 0 {
		t.Fatalf("remove: %d %q", r.Status, r.Body)
	}
	expectErr(t, tmLeave(t, base, owner.Token, org, team, u.ID), 404, "not_found")
	if m := tmMemberIDs(t, base, owner.Token, org, team); len(m) != 0 {
		t.Fatalf("members %v", m)
	}
}

// "A lead can add and remove members and leads in any team in their subtree, with one
// limit: a lead can only add users who are already in a team of that subtree. Only an org
// owner can add a user to their first team, or remove a user from their last team. A lead
// who tries either gets 403. This applies to leads removing themselves too."
func TestWhatALeadCanAndCannotDo(t *testing.T) {
	base := baseURL(t)
	w := tmNewTree(t, base)
	b, org := base, w.org
	ok := func(r resp, want int) {
		t.Helper()
		if r.Status != want {
			t.Fatalf("status %d, want %d: %s", r.Status, want, r.Body)
		}
	}
	ok(tmJoin(t, b, w.leadTor.Token, org, w.spo, w.memMus.ID, "member"), 201) // Music member into Sports
	ok(tmJoin(t, b, w.leadTor.Token, org, w.tor, w.memSpo.ID, "lead"), 201)   // Sports member up into Toronto as lead
	// a first team, or a user whose teams are all outside the lead's subtree
	expectErr(t, tmJoin(t, b, w.leadTor.Token, org, w.mus, w.free.ID, "member"), 403, "forbidden")
	mtlUser := tmStaff(t, b, w.owner, org)
	tmMustJoin(t, b, w.owner.Token, org, w.mtl, mtlUser.ID, "member")
	expectErr(t, tmJoin(t, b, w.leadTor.Token, org, w.mus, mtlUser.ID, "member"), 403, "forbidden")
	onlySports := tmStaff(t, b, w.owner, org)
	tmMustJoin(t, b, w.owner.Token, org, w.spo, onlySports.ID, "member")
	expectErr(t, tmJoin(t, b, w.leadMus.Token, org, w.mus, onlySports.ID, "member"), 403, "forbidden")
	// never up, sideways or in another tree; members and staff in no team never
	expectErr(t, tmJoin(t, b, w.leadMus.Token, org, w.tor, w.memMus.ID, "member"), 403, "forbidden")
	expectErr(t, tmJoin(t, b, w.leadMus.Token, org, w.spo, w.memMus.ID, "member"), 403, "forbidden")
	expectErr(t, tmJoin(t, b, w.leadTor.Token, org, w.mtl, w.memMus.ID, "member"), 403, "forbidden")
	expectErr(t, tmJoin(t, b, w.memMus.Token, org, w.mus, w.leadTor.ID, "member"), 403, "forbidden")
	expectErr(t, tmJoin(t, b, w.free.Token, org, w.mus, w.memSpo.ID, "member"), 403, "forbidden")
	expectErr(t, tmLeave(t, b, w.memMus.Token, org, w.mus, w.leadMus.ID), 403, "forbidden")
	expectErr(t, tmLeave(t, b, w.free.Token, org, w.mus, w.leadMus.ID), 403, "forbidden")
	// 404 before 403
	expectErr(t, tmJoin(t, b, w.leadTor.Token, org, w.mus, evNewUser(t, b).ID, "member"), 404, "not_found")
	expectErr(t, tmJoin(t, b, w.memMus.Token, org, "team_nope", w.memSpo.ID, "member"), 404, "not_found")
	expectErr(t, tmLeave(t, b, w.memMus.Token, org, w.mus, w.free.ID), 404, "not_found")
	// 403 before 400: a bad role from someone who may not add anyway
	expectErr(t, tmJoin(t, b, w.free.Token, org, w.mus, w.memSpo.ID, "boss"), 403, "forbidden")
	// removing: fine while the user keeps another team; 403 for the last one
	ok(tmLeave(t, b, w.leadTor.Token, org, w.spo, w.memMus.ID), 204)
	expectErr(t, tmLeave(t, b, w.leadTor.Token, org, w.mus, w.memMus.ID), 403, "forbidden")
	expectErr(t, tmLeave(t, b, w.leadMus.Token, org, w.mus, w.leadMus.ID), 403, "forbidden") // themselves, last team
	expectErr(t, tmLeave(t, b, w.leadTor.Token, org, w.tor, w.leadTor.ID), 403, "forbidden")
	// a lead adds and removes another lead inside the subtree
	ok(tmJoin(t, b, w.leadTor.Token, org, w.spo, w.leadMus.ID, "lead"), 201)
	ok(tmLeave(t, b, w.leadTor.Token, org, w.spo, w.leadMus.ID), 204)
	// a lead may leave a team when it is not their last one
	ok(tmJoin(t, b, w.owner.Token, org, w.mtl, w.leadMus.ID, "member"), 201)
	ok(tmLeave(t, b, w.leadMus.Token, org, w.mus, w.leadMus.ID), 204)
	// the owner does both things a lead cannot
	ok(tmJoin(t, b, w.owner.Token, org, w.mus, w.free.ID, "member"), 201)
	ok(tmLeave(t, b, w.owner.Token, org, w.mus, w.memMus.ID), 204)
}

// "Removing a user from the org removes them from all its teams."
func TestLeavingTheOrgLeavesEveryTeam(t *testing.T) {
	base := baseURL(t)
	w := tmNewTree(t, base)
	tmMustJoin(t, base, w.owner.Token, w.org, w.spo, w.memMus.ID, "lead")
	if r := do(t, "DELETE", base+"/api/orgs/"+w.org.ID+"/members/"+w.memMus.ID, w.owner.Token, nil); r.Status != 204 {
		t.Fatalf("remove from org: %d %s", r.Status, r.Body)
	}
	for _, team := range []string{w.mus, w.spo} {
		if _, in := tmMemberIDs(t, base, w.owner.Token, w.org, team)[w.memMus.ID]; in {
			t.Fatalf("still in %s", team)
		}
	}
	evAddMember(t, base, w.owner, w.org, w.memMus, "staff") // back as plain staff, in no team
	expectErr(t, tmJoin(t, base, w.leadTor.Token, w.org, w.mus, w.memMus.ID, "member"), 403, "forbidden")
	expectErr(t, tmLeave(t, base, w.owner.Token, w.org, w.mus, w.memMus.ID), 404, "not_found")
}
