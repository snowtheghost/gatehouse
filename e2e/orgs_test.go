package e2e

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// Piece 2: orgs and members (spec "API: auth, orgs and members" and the Permissions table).

var utcMillis = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$`)

func uniqSlug() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "org-" + hex.EncodeToString(b)
}

func createOrg(t *testing.T, base, token string) map[string]any {
	t.Helper()
	r := do(t, "POST", base+"/api/orgs", token, map[string]string{"name": "Acme", "slug": uniqSlug()})
	if r.Status != 201 {
		t.Fatalf("create org: %d %s", r.Status, r.Body)
	}
	return r.json(t)["org"].(map[string]any)
}

// newUser registers a fresh user and returns its id, email and token.
func newUser(t *testing.T, base string) (string, string, string) {
	t.Helper()
	email := uniqEmail()
	u, tok := register(t, base, email)
	return u["id"].(string), email, tok
}

func addMember(t *testing.T, base, token, orgID, email, role string) {
	t.Helper()
	r := do(t, "POST", base+"/api/orgs/"+orgID+"/members", token, map[string]string{"email": email, "role": role})
	if r.Status != 201 {
		t.Fatalf("add member: %d %s", r.Status, r.Body)
	}
}

func items(t *testing.T, r resp) []map[string]any {
	t.Helper()
	if r.Status != 200 {
		t.Fatalf("list: %d %s", r.Status, r.Body)
	}
	m := r.json(t)
	if _, ok := m["next_cursor"]; !ok {
		t.Fatalf("no next_cursor: %s", r.Body)
	}
	raw, ok := m["items"].([]any)
	if !ok {
		t.Fatalf("items is not a list: %s", r.Body)
	}
	out := make([]map[string]any, len(raw))
	for i, it := range raw {
		out[i] = it.(map[string]any)
	}
	return out
}

// roles maps user id to role for every member of the org (first page, limit 100).
func roles(t *testing.T, base, token, orgID string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, m := range items(t, do(t, "GET", base+"/api/orgs/"+orgID+"/members?limit=100", token, nil)) {
		out[m["user"].(map[string]any)["id"].(string)] = m["role"].(string)
	}
	return out
}

func countOwners(rs map[string]string) int {
	n := 0
	for _, r := range rs {
		if r == "owner" {
			n++
		}
	}
	return n
}

// "POST /api/orgs | Authenticated | name, slug | 201 {org}, and the creator becomes owner"
// "GET /api/orgs | 200 paginated list of orgs the caller belongs to, each with the caller's role"
// "GET /api/orgs/{orgId} | Member | 200 {org}"
func TestCreateOrgMakesCreatorOwner(t *testing.T) {
	base := baseURL(t)
	uid, _, tok := newUser(t, base)
	slug := uniqSlug()
	r := do(t, "POST", base+"/api/orgs", tok, map[string]string{"name": "Acme", "slug": slug})
	if r.Status != 201 {
		t.Fatalf("create: %d %s", r.Status, r.Body)
	}
	org := r.json(t)["org"].(map[string]any)
	if org["name"] != "Acme" || org["slug"] != slug || org["id"] == "" {
		t.Fatalf("org: %v", org)
	}
	if ts, _ := org["created_at"].(string); !utcMillis.MatchString(ts) {
		t.Fatalf("created_at %q", ts)
	}
	oid := org["id"].(string)

	mine := items(t, do(t, "GET", base+"/api/orgs", tok, nil))
	if len(mine) != 1 || mine[0]["id"] != oid || mine[0]["slug"] != slug || mine[0]["role"] != "owner" {
		t.Fatalf("my orgs: %v", mine)
	}
	got := do(t, "GET", base+"/api/orgs/"+oid, tok, nil)
	if got.Status != 200 || got.json(t)["org"].(map[string]any)["id"] != oid {
		t.Fatalf("get org: %d %s", got.Status, got.Body)
	}
	ms := items(t, do(t, "GET", base+"/api/orgs/"+oid+"/members", tok, nil))
	if len(ms) != 1 || ms[0]["role"] != "owner" || ms[0]["user"].(map[string]any)["id"] != uid {
		t.Fatalf("members: %v", ms)
	}
	for _, k := range []string{"password", "password_hash", "token"} {
		if _, ok := ms[0]["user"].(map[string]any)[k]; ok {
			t.Fatalf("user object carries %s", k)
		}
	}
}

// "Slugs are lowercase letters, digits and hyphens, 3 to 40 characters, unique."
func TestSlugRules(t *testing.T) {
	base := baseURL(t)
	_, _, tok := newUser(t, base)
	for _, bad := range []string{"ab", strings.Repeat("x", 41), "Has-Upper", "under_score", "space here", "", "é-accent", " abc", "abc\n"} {
		expectErr(t, do(t, "POST", base+"/api/orgs", tok, map[string]string{"name": "n", "slug": bad}), 400, "validation_error")
	}
	suffix := uniqSlug()[4:]
	for _, good := range []string{"a-" + suffix, (strings.Repeat("a", 28) + suffix)[:40], "1-" + suffix + "-z"} {
		if r := do(t, "POST", base+"/api/orgs", tok, map[string]string{"name": "n", "slug": good}); r.Status != 201 {
			t.Fatalf("slug %q: %d %s", good, r.Status, r.Body)
		}
	}
	for _, body := range []any{map[string]any{"name": "", "slug": uniqSlug()}, map[string]any{"slug": uniqSlug()},
		map[string]any{"name": nil, "slug": nil}, map[string]any{"name": 5, "slug": []string{"x"}}} {
		expectErr(t, do(t, "POST", base+"/api/orgs", tok, body), 400, "validation_error")
	}
}

// "A duplicate returns 409 slug_taken."
func TestDuplicateSlugIs409(t *testing.T) {
	base := baseURL(t)
	_, _, tok := newUser(t, base)
	org := createOrg(t, base, tok)
	_, _, tok2 := newUser(t, base)
	expectErr(t, do(t, "POST", base+"/api/orgs", tok2, map[string]string{"name": "n", "slug": org["slug"].(string)}), 409, "slug_taken")
}

func TestOrgRoutesNeedAToken(t *testing.T) {
	base := baseURL(t)
	expectErr(t, do(t, "POST", base+"/api/orgs", "", map[string]string{"name": "n", "slug": uniqSlug()}), 401, "unauthenticated")
	expectErr(t, do(t, "GET", base+"/api/orgs", "", nil), 401, "unauthenticated")
	expectErr(t, do(t, "GET", base+"/api/orgs/org_nope/members", "bad-token", nil), 401, "unauthenticated")
	expectErr(t, do(t, "DELETE", base+"/api/orgs/org_nope/members/usr_x", "", nil), 401, "unauthenticated")
}

// "A non-member gets 404 for anything inside an org." / "Cross-tenant access is always a 404, never a 403."
func TestNonMemberGets404Everywhere(t *testing.T) {
	base := baseURL(t)
	ownerID, _, otok := newUser(t, base)
	oid := createOrg(t, base, otok)["id"].(string)
	_, strangerEmail, stranger := newUser(t, base)
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/orgs/" + oid, nil},
		{"GET", "/api/orgs/" + oid + "/members", nil},
		{"POST", "/api/orgs/" + oid + "/members", map[string]string{"email": strangerEmail, "role": "owner"}},
		{"POST", "/api/orgs/" + oid + "/members", "{bad json"},
		{"PATCH", "/api/orgs/" + oid + "/members/" + ownerID, map[string]string{"role": "staff"}},
		{"DELETE", "/api/orgs/" + oid + "/members/" + ownerID, nil},
	} {
		expectErr(t, do(t, c.method, base+c.path, stranger, c.body), 404, "not_found")
	}
	if got := items(t, do(t, "GET", base+"/api/orgs", stranger, nil)); len(got) != 0 {
		t.Fatalf("stranger sees orgs: %v", got)
	}
	// unknown and junk org ids look the same as someone else's org
	for _, id := range []string{"nope", "org_aaaaaaaaaaaaaaaaaaaaaaaaaa", "ORG-%25"} {
		expectErr(t, do(t, "GET", base+"/api/orgs/"+id, stranger, nil), 404, "not_found")
	}
	if rs := roles(t, base, otok, oid); len(rs) != 1 || rs[ownerID] != "owner" {
		t.Fatalf("stranger changed the org: %v", rs)
	}
}

// "Adding a member requires an existing user with that email, otherwise 404. Adding someone who is
// already a member returns 409 already_member, whatever the role."
func TestAddMemberRules(t *testing.T) {
	base := baseURL(t)
	_, _, otok := newUser(t, base)
	oid := createOrg(t, base, otok)["id"].(string)
	uid, email, utok := newUser(t, base)
	members := base + "/api/orgs/" + oid + "/members"

	r := do(t, "POST", members, otok, map[string]string{"email": strings.ToUpper(email), "role": "staff"})
	if r.Status != 201 {
		t.Fatalf("add: %d %s", r.Status, r.Body)
	}
	m := r.json(t)
	if m["role"] != "staff" || m["user"].(map[string]any)["id"] != uid || m["user"].(map[string]any)["email"] != email {
		t.Fatalf("add body: %s", r.Body)
	}
	expectErr(t, do(t, "POST", members, otok, map[string]string{"email": email, "role": "staff"}), 409, "already_member")
	expectErr(t, do(t, "POST", members, otok, map[string]string{"email": email, "role": "owner"}), 409, "already_member")
	expectErr(t, do(t, "POST", members, otok, map[string]string{"email": uniqEmail(), "role": "staff"}), 404, "not_found")
	for _, body := range []any{
		map[string]string{"email": email, "role": "Owner"},
		map[string]string{"email": email},
		map[string]string{"role": "staff"},
		map[string]string{"email": "not-an-email", "role": "staff"},
		map[string]any{"email": email, "role": "staff", "org_id": "x"},
		"{bad json",
	} {
		expectErr(t, do(t, "POST", members, otok, body), 400, "validation_error")
	}
	mine := items(t, do(t, "GET", base+"/api/orgs", utok, nil))
	if len(mine) != 1 || mine[0]["id"] != oid || mine[0]["role"] != "staff" {
		t.Fatalf("new member's orgs: %v", mine)
	}
}

// Permissions: "Manage members and webhooks | Owner Yes | Staff No"; "View org ... | Staff Yes".
// "A member forbidden from an action in their own org gets 403 forbidden."
func TestStaffCannotManageMembers(t *testing.T) {
	base := baseURL(t)
	ownerID, _, otok := newUser(t, base)
	oid := createOrg(t, base, otok)["id"].(string)
	staffID, staffEmail, stok := newUser(t, base)
	addMember(t, base, otok, oid, staffEmail, "staff")
	_, otherEmail, _ := newUser(t, base)
	members := base + "/api/orgs/" + oid + "/members"

	expectErr(t, do(t, "POST", members, stok, map[string]string{"email": otherEmail, "role": "staff"}), 403, "forbidden")
	expectErr(t, do(t, "PATCH", members+"/"+staffID, stok, map[string]string{"role": "owner"}), 403, "forbidden")
	expectErr(t, do(t, "PATCH", members+"/"+ownerID, stok, map[string]string{"role": "staff"}), 403, "forbidden")
	expectErr(t, do(t, "DELETE", members+"/"+ownerID, stok, nil), 403, "forbidden")
	expectErr(t, do(t, "DELETE", members+"/"+staffID, stok, nil), 403, "forbidden")
	// 403 comes before 400
	expectErr(t, do(t, "POST", members, stok, map[string]any{"nope": 1}), 403, "forbidden")
	expectErr(t, do(t, "PATCH", members+"/"+ownerID, stok, "{bad json"), 403, "forbidden")
	// staff can view the org and its members
	if r := do(t, "GET", base+"/api/orgs/"+oid, stok, nil); r.Status != 200 {
		t.Fatalf("staff get org: %d %s", r.Status, r.Body)
	}
	if rs := roles(t, base, stok, oid); len(rs) != 2 || rs[ownerID] != "owner" || rs[staffID] != "staff" {
		t.Fatalf("roles after staff attempts: %v", rs)
	}
}

// "PATCH or DELETE for a user who isn't a member returns 404." 404 comes before 403 and 400.
func TestPatchDeleteNonMemberIs404(t *testing.T) {
	base := baseURL(t)
	_, _, otok := newUser(t, base)
	oid := createOrg(t, base, otok)["id"].(string)
	strangerID, _, _ := newUser(t, base)
	_, staffEmail, stok := newUser(t, base)
	addMember(t, base, otok, oid, staffEmail, "staff")
	members := base + "/api/orgs/" + oid + "/members/"

	expectErr(t, do(t, "PATCH", members+strangerID, otok, map[string]string{"role": "staff"}), 404, "not_found")
	expectErr(t, do(t, "DELETE", members+strangerID, otok, nil), 404, "not_found")
	expectErr(t, do(t, "PATCH", members+strangerID, otok, map[string]string{"role": "boss"}), 404, "not_found")
	expectErr(t, do(t, "PATCH", members+"usr_nobody", otok, map[string]string{"role": "staff"}), 404, "not_found")
	expectErr(t, do(t, "DELETE", members+"Not%20An%20Id", otok, nil), 404, "not_found")
	expectErr(t, do(t, "PATCH", members+strangerID, stok, map[string]string{"role": "owner"}), 404, "not_found")
	// a member of another org is not a member of this one
	_, _, otok2 := newUser(t, base)
	oid2 := createOrg(t, base, otok2)["id"].(string)
	staff2ID, staff2Email, _ := newUser(t, base)
	addMember(t, base, otok2, oid2, staff2Email, "staff")
	expectErr(t, do(t, "DELETE", members+staff2ID, otok, nil), 404, "not_found")
	if rs := roles(t, base, otok2, oid2); rs[staff2ID] != "staff" {
		t.Fatalf("other org changed: %v", rs)
	}
}

// "When a request has several problems, return the first that applies in this order: 401, 404,
// 403, 400, then 409." (D8) The user or member is resolved first, then the role, then the state.
func TestMemberRoutes404Before400Before409(t *testing.T) {
	base := baseURL(t)
	ownerID, _, otok := newUser(t, base)
	oid := createOrg(t, base, otok)["id"].(string)
	staffID, staffEmail, _ := newUser(t, base)
	addMember(t, base, otok, oid, staffEmail, "staff")
	strangerID, strangerEmail, _ := newUser(t, base)
	members := base + "/api/orgs/" + oid + "/members"

	// 404 before 400: no user has the email, and the role is invalid
	expectErr(t, do(t, "POST", members, otok, map[string]string{"email": uniqEmail(), "role": "king"}), 404, "not_found")
	expectErr(t, do(t, "POST", members, otok, map[string]any{"email": uniqEmail(), "role": 7}), 404, "not_found")
	expectErr(t, do(t, "POST", members, otok, map[string]any{"email": uniqEmail()}), 404, "not_found")
	// an email that cannot name a user (missing, not a string, not shaped like one) stays 400
	expectErr(t, do(t, "POST", members, otok, map[string]any{"role": "king"}), 400, "validation_error")
	expectErr(t, do(t, "POST", members, otok, map[string]any{"email": 7, "role": "staff"}), 400, "validation_error")
	expectErr(t, do(t, "POST", members, otok, map[string]any{"email": "not-an-email", "role": 7}), 400, "validation_error")
	// 404 before 400: the user is not a member, and the role is invalid
	expectErr(t, do(t, "PATCH", members+"/"+strangerID, otok, map[string]string{"role": "king"}), 404, "not_found")
	// a known user and an invalid role: 400, also when they are already a member (400 before 409)
	expectErr(t, do(t, "POST", members, otok, map[string]string{"email": strangerEmail, "role": "king"}), 400, "validation_error")
	expectErr(t, do(t, "POST", members, otok, map[string]any{"email": strangerEmail, "role": 7}), 400, "validation_error")
	expectErr(t, do(t, "POST", members, otok, map[string]string{"email": staffEmail, "role": "king"}), 400, "validation_error")
	// an existing member and an invalid role: 400, also for the last owner (400 before 409)
	expectErr(t, do(t, "PATCH", members+"/"+staffID, otok, map[string]string{"role": "king"}), 400, "validation_error")
	expectErr(t, do(t, "PATCH", members+"/"+ownerID, otok, map[string]string{"role": "king"}), 400, "validation_error")
	if rs := roles(t, base, otok, oid); len(rs) != 2 || rs[ownerID] != "owner" || rs[staffID] != "staff" {
		t.Fatalf("roles changed: %v", rs)
	}
}

// "PATCH /api/orgs/{orgId}/members/{userId} | Owner | role | 200 {user, role}"
// "DELETE /api/orgs/{orgId}/members/{userId} | Owner | (none) | 204"
func TestChangeRoleAndRemove(t *testing.T) {
	base := baseURL(t)
	ownerID, _, otok := newUser(t, base)
	oid := createOrg(t, base, otok)["id"].(string)
	staffID, staffEmail, stok := newUser(t, base)
	addMember(t, base, otok, oid, staffEmail, "staff")
	member := base + "/api/orgs/" + oid + "/members/" + staffID

	r := do(t, "PATCH", member, otok, map[string]string{"role": "owner"})
	if r.Status != 200 || r.json(t)["role"] != "owner" || r.json(t)["user"].(map[string]any)["id"] != staffID {
		t.Fatalf("promote: %d %s", r.Status, r.Body)
	}
	for _, body := range []any{map[string]string{"role": "boss"}, map[string]string{}, map[string]any{"role": 1},
		map[string]string{"role": "staff", "user_id": ownerID}} {
		expectErr(t, do(t, "PATCH", member, otok, body), 400, "validation_error")
	}
	// the promoted owner can now manage members, including demoting the creator
	r = do(t, "PATCH", base+"/api/orgs/"+oid+"/members/"+ownerID, stok, map[string]string{"role": "staff"})
	if r.Status != 200 || r.json(t)["role"] != "staff" {
		t.Fatalf("demote creator: %d %s", r.Status, r.Body)
	}
	if mine := items(t, do(t, "GET", base+"/api/orgs", otok, nil)); len(mine) != 1 || mine[0]["role"] != "staff" {
		t.Fatalf("creator's orgs: %v", mine)
	}
	// setting the same role is a no-op 200
	if r := do(t, "PATCH", member, stok, map[string]string{"role": "owner"}); r.Status != 200 {
		t.Fatalf("same role: %d %s", r.Status, r.Body)
	}
	if r := do(t, "DELETE", base+"/api/orgs/"+oid+"/members/"+ownerID, stok, nil); r.Status != 204 || len(r.Body) != 0 {
		t.Fatalf("remove: %d %s", r.Status, r.Body)
	}
	expectErr(t, do(t, "GET", base+"/api/orgs/"+oid, otok, nil), 404, "not_found")
	if mine := items(t, do(t, "GET", base+"/api/orgs", otok, nil)); len(mine) != 0 {
		t.Fatalf("removed member still lists the org: %v", mine)
	}
	expectErr(t, do(t, "DELETE", base+"/api/orgs/"+oid+"/members/"+ownerID, stok, nil), 404, "not_found")
}

// "An org must always have at least one owner. Removing or demoting the last owner returns 409 last_owner"
func TestLastOwnerCannotLeaveOrBeDemoted(t *testing.T) {
	base := baseURL(t)
	ownerID, _, otok := newUser(t, base)
	oid := createOrg(t, base, otok)["id"].(string)
	staffID, staffEmail, _ := newUser(t, base)
	addMember(t, base, otok, oid, staffEmail, "staff")
	me := base + "/api/orgs/" + oid + "/members/" + ownerID
	expectErr(t, do(t, "DELETE", me, otok, nil), 409, "last_owner")
	expectErr(t, do(t, "PATCH", me, otok, map[string]string{"role": "staff"}), 409, "last_owner")
	// staff rows can still be changed and removed
	if r := do(t, "PATCH", base+"/api/orgs/"+oid+"/members/"+staffID, otok, map[string]string{"role": "staff"}); r.Status != 200 {
		t.Fatalf("staff to staff: %d %s", r.Status, r.Body)
	}
	if r := do(t, "DELETE", base+"/api/orgs/"+oid+"/members/"+staffID, otok, nil); r.Status != 204 {
		t.Fatalf("remove staff: %d %s", r.Status, r.Body)
	}
	if rs := roles(t, base, otok, oid); len(rs) != 1 || rs[ownerID] != "owner" {
		t.Fatalf("roles: %v", rs)
	}
}

// Pagination over both lists: default 50, cursors, oldest first.
func TestOrgAndMemberListsPaginate(t *testing.T) {
	base := baseURL(t)
	_, _, tok := newUser(t, base)
	var slugs []string
	for i := 0; i < 3; i++ {
		slugs = append(slugs, createOrg(t, base, tok)["slug"].(string))
	}
	p1 := do(t, "GET", base+"/api/orgs?limit=2", tok, nil)
	got := items(t, p1)
	cur, _ := p1.json(t)["next_cursor"].(string)
	if len(got) != 2 || got[0]["slug"] != slugs[0] || got[1]["slug"] != slugs[1] || cur == "" {
		t.Fatalf("page 1: %s", p1.Body)
	}
	p2 := do(t, "GET", base+"/api/orgs?limit=2&cursor="+cur, tok, nil)
	if got := items(t, p2); len(got) != 1 || got[0]["slug"] != slugs[2] || p2.json(t)["next_cursor"] != nil {
		t.Fatalf("page 2: %s", p2.Body)
	}
	expectErr(t, do(t, "GET", base+"/api/orgs?limit=0", tok, nil), 400, "validation_error")
	expectErr(t, do(t, "GET", base+"/api/orgs?cursor=made-up", tok, nil), 400, "validation_error")

	oid := createOrg(t, base, tok)["id"].(string)
	var ids []string
	for i := 0; i < 3; i++ {
		_, email, _ := newUser(t, base)
		addMember(t, base, tok, oid, email, "staff")
		ids = append(ids, email)
	}
	m1 := do(t, "GET", base+"/api/orgs/"+oid+"/members?limit=3", tok, nil)
	ms := items(t, m1)
	mcur, _ := m1.json(t)["next_cursor"].(string)
	if len(ms) != 3 || ms[0]["role"] != "owner" || ms[1]["user"].(map[string]any)["email"] != ids[0] || mcur == "" {
		t.Fatalf("members page 1: %s", m1.Body)
	}
	m2 := do(t, "GET", base+"/api/orgs/"+oid+"/members?limit=3&cursor="+mcur, tok, nil)
	if ms := items(t, m2); len(ms) != 1 || ms[0]["user"].(map[string]any)["email"] != ids[2] {
		t.Fatalf("members page 2: %s", m2.Body)
	}
	// a cursor from one list is refused on another
	expectErr(t, do(t, "GET", base+"/api/orgs/"+oid+"/members?cursor="+cur, tok, nil), 400, "validation_error")
}

// --- Concurrency -------------------------------------------------------------------

func parallel(n int, f func(i int) resp) []resp {
	out := make([]resp, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			out[i] = f(i)
		}(i)
	}
	wg.Wait()
	return out
}

// "... returns 409 last_owner, also when two owners demote each other at the same moment."
// 20 orgs, each with two owners demoting each other at once: 40 requests in parallel.
func TestTwoOwnersDemotingEachOtherConcurrently(t *testing.T) {
	base := baseURL(t)
	const orgsN = 20
	type pair struct{ oid, aID, aTok, bID, bTok string }
	pairs := make([]pair, orgsN)
	for i := range pairs {
		aID, _, aTok := newUser(t, base)
		oid := createOrg(t, base, aTok)["id"].(string)
		bID, bEmail, bTok := newUser(t, base)
		addMember(t, base, aTok, oid, bEmail, "owner")
		pairs[i] = pair{oid, aID, aTok, bID, bTok}
	}
	rs := parallel(2*orgsN, func(i int) resp {
		p := pairs[i/2]
		actor, target := p.aTok, p.bID
		if i%2 == 1 {
			actor, target = p.bTok, p.aID
		}
		return do(t, "PATCH", base+"/api/orgs/"+p.oid+"/members/"+target, actor, map[string]string{"role": "staff"})
	})
	for i, p := range pairs {
		a, b := rs[2*i], rs[2*i+1]
		if a.Status == 200 && b.Status == 200 {
			t.Fatalf("org %d: both demotions succeeded", i)
		}
		if a.Status != 200 && b.Status != 200 {
			t.Fatalf("org %d: neither demotion succeeded: %d %s / %d %s", i, a.Status, a.Body, b.Status, b.Body)
		}
		loser := b
		if b.Status == 200 {
			loser = a
		}
		// the loser was either still an owner (409 last_owner) or already demoted (403)
		if c := loser.errCode(t); !(loser.Status == 409 && c == "last_owner") && !(loser.Status == 403 && c == "forbidden") {
			t.Fatalf("org %d: loser got %d %s", i, loser.Status, loser.Body)
		}
		tok := p.aTok
		if countOwners(roles(t, base, tok, p.oid)) != 1 {
			t.Fatalf("org %d: owners %v", i, roles(t, base, tok, p.oid))
		}
	}
}

// 25 owners of one org all leave at the same moment: exactly 24 succeed, one gets
// 409 last_owner and stays the only owner.
func TestOwnersLeavingConcurrentlyKeepOne(t *testing.T) {
	base := baseURL(t)
	const n = 25
	ids, toks := make([]string, n), make([]string, n)
	ids[0], _, toks[0] = newUser(t, base)
	oid := createOrg(t, base, toks[0])["id"].(string)
	for i := 1; i < n; i++ {
		var email string
		ids[i], email, toks[i] = newUser(t, base)
		addMember(t, base, toks[0], oid, email, "owner")
	}
	rs := parallel(n, func(i int) resp {
		return do(t, "DELETE", base+"/api/orgs/"+oid+"/members/"+ids[i], toks[i], nil)
	})
	ok, last := 0, -1
	for i, r := range rs {
		switch {
		case r.Status == 204:
			ok++
		case r.Status == 409 && r.errCode(t) == "last_owner":
			last = i
		default:
			t.Fatalf("owner %d: %d %s", i, r.Status, r.Body)
		}
	}
	if ok != n-1 || last < 0 {
		t.Fatalf("%d left, last owner index %d", ok, last)
	}
	if rs := roles(t, base, toks[last], oid); len(rs) != 1 || rs[ids[last]] != "owner" {
		t.Fatalf("roles after: %v", rs)
	}
}

// 30 owners each demote the next one round a ring at once: never zero owners, and every
// request is 200, 403 (actor was demoted first) or 409 last_owner.
func TestRingOfDemotionsNeverLeavesNoOwner(t *testing.T) {
	base := baseURL(t)
	const n = 30
	ids, toks := make([]string, n), make([]string, n)
	ids[0], _, toks[0] = newUser(t, base)
	oid := createOrg(t, base, toks[0])["id"].(string)
	for i := 1; i < n; i++ {
		var email string
		ids[i], email, toks[i] = newUser(t, base)
		addMember(t, base, toks[0], oid, email, "owner")
	}
	rs := parallel(n, func(i int) resp {
		return do(t, "PATCH", base+"/api/orgs/"+oid+"/members/"+ids[(i+1)%n], toks[i], map[string]string{"role": "staff"})
	})
	ok := 0
	for i, r := range rs {
		switch {
		case r.Status == 200:
			ok++
		case r.Status == 403 && r.errCode(t) == "forbidden", r.Status == 409 && r.errCode(t) == "last_owner":
		default:
			t.Fatalf("owner %d: %d %s", i, r.Status, r.Body)
		}
	}
	// any member can list; find one still in the org
	var after map[string]string
	for _, tok := range toks {
		if r := do(t, "GET", base+"/api/orgs/"+oid+"/members?limit=100", tok, nil); r.Status == 200 {
			after = roles(t, base, tok, oid)
			break
		}
	}
	owners := countOwners(after)
	if owners < 1 || len(after) != n || ok != n-owners {
		t.Fatalf("%d demotions succeeded, %d owners left: %v", ok, owners, after)
	}
}

// Concurrent adds of the same user: exactly one 201, the rest 409 already_member.
func TestConcurrentAddSameUser(t *testing.T) {
	base := baseURL(t)
	_, _, otok := newUser(t, base)
	oid := createOrg(t, base, otok)["id"].(string)
	_, email, _ := newUser(t, base)
	rs := parallel(20, func(i int) resp {
		role := "staff"
		if i%2 == 0 {
			role = "owner"
		}
		return do(t, "POST", base+"/api/orgs/"+oid+"/members", otok, map[string]string{"email": email, "role": role})
	})
	created := 0
	for _, r := range rs {
		switch {
		case r.Status == 201:
			created++
		case r.Status == 409 && r.errCode(t) == "already_member":
		default:
			t.Fatalf("%d %s", r.Status, r.Body)
		}
	}
	if created != 1 || len(roles(t, base, otok, oid)) != 2 {
		t.Fatalf("created %d", created)
	}
}

// Concurrent creates with one slug: exactly one 201, the rest 409 slug_taken.
func TestConcurrentSameSlug(t *testing.T) {
	base := baseURL(t)
	slug := uniqSlug()
	toks := make([]string, 20)
	for i := range toks {
		_, _, toks[i] = newUser(t, base)
	}
	rs := parallel(len(toks), func(i int) resp {
		return do(t, "POST", base+"/api/orgs", toks[i], map[string]string{"name": fmt.Sprint("Org ", i), "slug": slug})
	})
	created := 0
	for _, r := range rs {
		switch {
		case r.Status == 201:
			created++
		case r.Status == 409 && r.errCode(t) == "slug_taken":
		default:
			t.Fatalf("%d %s", r.Status, r.Body)
		}
	}
	if created != 1 {
		t.Fatalf("created %d orgs with one slug", created)
	}
}
