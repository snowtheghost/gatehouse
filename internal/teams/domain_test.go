package teams

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

func ptr(s string) *string { return &s }

func code(err error) string {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

func TestOwnerScopeCoversAndLeadsEverything(t *testing.T) {
	s := OwnerScope()
	if !s.All() || !s.LeadsAll() || !s.LeadsAny() {
		t.Fatal("an owner covers and leads everything")
	}
	for _, id := range []*string{nil, ptr("team_a")} {
		if !s.Covers(id) || !s.Leads(id) {
			t.Fatalf("owner on %v", id)
		}
	}
}

func TestStaffInNoTeamCoversEverythingLeadsNothing(t *testing.T) {
	s := StaffScope(nil)
	if !s.All() || s.LeadsAll() || s.LeadsAny() {
		t.Fatalf("staff in no team: All %v LeadsAll %v LeadsAny %v", s.All(), s.LeadsAll(), s.LeadsAny())
	}
	if !s.Covers(nil) || !s.Covers(ptr("team_a")) {
		t.Fatal("staff in no team covers every event (rule 3)")
	}
	if s.Leads(nil) || s.Leads(ptr("team_a")) {
		t.Fatal("staff in no team leads nothing")
	}
	if ids := s.CoveredIDs(); ids == nil || len(ids) != 0 {
		t.Fatalf("CoveredIDs %v, want an empty non-nil slice", ids)
	}
}

// Toronto (lead) > Music, Sports; member of Montreal. The rows are what ScopeRows returns:
// the union of the subtrees, Leads where a lead's subtree reaches.
func TestStaffInTeamsCoversTheirSubtreesOnly(t *testing.T) {
	s := StaffScope([]ScopeRow{{"tor", true}, {"mus", true}, {"spo", true}, {"mtl", false}})
	if s.All() || s.LeadsAll() || !s.LeadsAny() {
		t.Fatal("staff in teams is filtered")
	}
	if !s.Covers(nil) {
		t.Fatal("an event with no team is covered by everyone")
	}
	if s.Leads(nil) {
		t.Fatal("nobody but an owner leads an event with no team")
	}
	for _, id := range []string{"tor", "mus", "spo", "mtl"} {
		if !s.Covers(&id) {
			t.Fatalf("covers %s", id)
		}
	}
	if s.Covers(ptr("other")) {
		t.Fatal("never sideways")
	}
	if !s.Leads(ptr("mus")) || s.Leads(ptr("mtl")) {
		t.Fatal("leads the lead subtree only, not where only a member")
	}
	cov, led := s.CoveredIDs(), s.LedIDs()
	slices.Sort(cov)
	slices.Sort(led)
	if !slices.Equal(cov, []string{"mtl", "mus", "spo", "tor"}) || !slices.Equal(led, []string{"mus", "spo", "tor"}) {
		t.Fatalf("CoveredIDs %v LedIDs %v", cov, led)
	}
}

func TestMemberOnlyLeadsNothing(t *testing.T) {
	s := StaffScope([]ScopeRow{{"mus", false}})
	if s.LeadsAny() || s.Leads(ptr("mus")) || len(s.LedIDs()) != 0 {
		t.Fatal("a team member leads nothing")
	}
}

func TestMayCreate(t *testing.T) {
	lead := StaffScope([]ScopeRow{{"tor", true}, {"mus", true}})
	if mayCreate(lead, nil) || !mayCreate(OwnerScope(), nil) {
		t.Fatal("root teams: owners only")
	}
	if !mayCreate(lead, ptr("mus")) || mayCreate(lead, ptr("mtl")) {
		t.Fatal("child teams: under a team the caller leads")
	}
}

func TestMayAddAndRemove(t *testing.T) {
	lead := StaffScope([]ScopeRow{{"tor", true}, {"mus", true}, {"x", false}})
	if mayAdd(lead, nil) || !mayAdd(OwnerScope(), nil) {
		t.Fatal("first team: owners only")
	}
	if !mayAdd(lead, []string{"mtl", "mus"}) || mayAdd(lead, []string{"mtl", "x"}) {
		t.Fatal("a lead adds only users already in a team they lead")
	}
	if mayRemove(lead, 1) || !mayRemove(lead, 2) || !mayRemove(OwnerScope(), 1) {
		t.Fatal("last team: owners only")
	}
}

// chain builds L1 > L2 > ... > Ln.
func chain(n int) Tree {
	t := Tree{"L1": ""}
	for i := 2; i <= n; i++ {
		t[level(i)] = level(i - 1)
	}
	return t
}

func level(i int) string { return "L" + string(rune('0'+i)) }

func TestCreateDepth(t *testing.T) {
	tr := chain(5)
	if err := CheckCreate(tr, "L4"); err != nil {
		t.Fatalf("level 5 is allowed: %v", err)
	}
	if code(CheckCreate(tr, "L5")) != apperr.TeamTooDeep {
		t.Fatal("level 6 is team_too_deep")
	}
	if err := CheckCreate(tr, ""); err != nil {
		t.Fatal(err)
	}
}

func TestMoveDepthCountsTheMovedSubtree(t *testing.T) {
	tr := chain(5)
	tr["A"], tr["B"] = "", "A" // A > B: two levels
	if err := CheckMove(tr, "A", "L3"); err != nil {
		t.Fatalf("A at 4, B at 5: %v", err)
	}
	if code(CheckMove(tr, "A", "L4")) != apperr.TeamTooDeep {
		t.Fatal("B would be at 6")
	}
	if code(CheckMove(tr, "B", "L5")) != apperr.TeamTooDeep {
		t.Fatal("a leaf under level 5")
	}
	if err := CheckMove(tr, "L2", ""); err != nil {
		t.Fatalf("moving to root: %v", err)
	}
}

func TestMoveCycle(t *testing.T) {
	tr := chain(3)
	for _, parent := range []string{"L1", "L2", "L3"} {
		if code(CheckMove(tr, "L1", parent)) != apperr.TeamCycle {
			t.Fatalf("L1 under %s is team_cycle", parent)
		}
	}
	if code(CheckMove(tr, "L3", "L3")) != apperr.TeamCycle {
		t.Fatal("a team under itself is team_cycle")
	}
	if err := CheckMove(tr, "L3", "L1"); err != nil {
		t.Fatalf("moving up is fine: %v", err)
	}
}

func TestNameAndRole(t *testing.T) {
	if n, err := NewName("  Music  "); err != nil || n != "Music" {
		t.Fatalf("%q %v", n, err)
	}
	for _, bad := range []string{"", "   ", strings.Repeat("x", MaxNameChars+1)} {
		if code(func() error { _, err := NewName(bad); return err }()) != apperr.Validation {
			t.Fatalf("name %q must be 400", bad)
		}
	}
	if _, err := NewName(strings.Repeat("é", MaxNameChars)); err != nil {
		t.Fatal("200 characters is allowed")
	}
	for _, r := range []string{"lead", "member"} {
		if _, err := ParseRole(r); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []string{"", "owner", "staff", "Lead"} {
		if _, err := ParseRole(r); code(err) != apperr.Validation {
			t.Fatalf("role %q must be 400", r)
		}
	}
}
