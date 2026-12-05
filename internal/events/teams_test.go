package events

import (
	"encoding/json"
	"testing"

	"github.com/snowtheghost/gatehouse/internal/teams"
)

// The tree: Toronto > Music, Toronto > Sports, Montreal. Scopes as teams.ScopeFor builds
// them: the union of the subtrees of the user's teams, led where they are lead.
var (
	tor, mus, spo, mtl = "team_tor", "team_mus", "team_spo", "team_mtl"
	owner              = teams.OwnerScope()
	freeStaff          = teams.StaffScope(nil) // staff in no team
	leadTor            = teams.StaffScope([]teams.ScopeRow{{TeamID: tor, Leads: true}, {TeamID: mus, Leads: true}, {TeamID: spo, Leads: true}})
	leadMus            = teams.StaffScope([]teams.ScopeRow{{TeamID: mus, Leads: true}})
	memMus             = teams.StaffScope([]teams.ScopeRow{{TeamID: mus}})
)

func p(s string) *string { return &s }

// "On create, staff in teams can set team_id to no team or to any team whose events they
// would cover. Staff in no team can set any team of the org." D13: otherwise 403.
func TestCheckCreateTeam(t *testing.T) {
	for _, c := range []struct {
		name string
		sc   teams.Scope
		team *string
		want string
	}{
		{"owner, any team", owner, p(mtl), ""}, {"owner, none", owner, nil, ""},
		{"staff in no team, any team", freeStaff, p(mtl), ""}, {"staff in no team, none", freeStaff, nil, ""},
		{"member, own team", memMus, p(mus), ""}, {"member, none", memMus, nil, ""},
		{"member, parent", memMus, p(tor), "forbidden"}, {"member, sibling", memMus, p(spo), "forbidden"},
		{"member, other root", memMus, p(mtl), "forbidden"},
		{"lead, down the tree", leadTor, p(spo), ""}, {"lead, other root", leadTor, p(mtl), "forbidden"},
	} {
		if got := code(CheckCreateTeam(c.sc, c.team)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// "Changing an existing event's team_id needs ... the org owner role, or leading the event's
// current team and the new team. Leads can't move an event to no team. Anyone else gets 403."
// D14: only an owner gives a no-team event a team.
func TestCheckMove(t *testing.T) {
	for _, c := range []struct {
		name     string
		sc       teams.Scope
		from, to *string
		want     string
	}{
		{"owner anywhere", owner, p(mus), p(mtl), ""}, {"owner to none", owner, p(mus), nil, ""},
		{"owner from none", owner, nil, p(mus), ""},
		{"lead of both", leadTor, p(mus), p(spo), ""}, {"lead of both, up", leadTor, p(mus), p(tor), ""},
		{"lead to none", leadTor, p(mus), nil, "forbidden"}, {"lead from none (D14)", leadTor, nil, p(mus), "forbidden"},
		{"lead of the source only", leadMus, p(mus), p(spo), "forbidden"}, {"lead of the target only", leadMus, p(spo), p(mus), "forbidden"},
		{"lead to another root", leadTor, p(mus), p(mtl), "forbidden"},
		{"member", memMus, p(mus), p(mus + "x"), "forbidden"}, {"member to none", memMus, p(mus), nil, "forbidden"},
		{"staff in no team", freeStaff, p(mus), p(spo), "forbidden"}, {"staff in no team from none", freeStaff, nil, p(mus), "forbidden"},
	} {
		if got := code(CheckMove(c.sc, c.from, c.to)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Wren 1:11: on PATCH an absent team_id keeps the team, null moves to no team, an id moves
// there; sending the current team is no change. On create, absent and null both mean none.
func TestTeamIDAbsentNullOrSet(t *testing.T) {
	decode := func(body string) EventFields {
		var f EventFields
		if err := json.Unmarshal([]byte(body), &f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	inMus := Event{Title: "Show", TeamID: p(mus)}
	inNone := Event{Title: "Show"}
	for _, c := range []struct {
		name    string
		e       Event
		body    string
		to      *string
		changed bool
	}{
		{"absent keeps the team", inMus, `{"title":"x"}`, p(mus), false},
		{"null moves to no team", inMus, `{"team_id":null}`, nil, true},
		{"an id moves there", inMus, `{"team_id":"team_spo"}`, p(spo), true},
		{"the same team is no change", inMus, `{"team_id":"team_mus"}`, p(mus), false},
		{"absent on a no-team event", inNone, `{}`, nil, false},
		{"null on a no-team event is no change", inNone, `{"team_id":null}`, nil, false},
		{"an id on a no-team event", inNone, `{"team_id":"team_mus"}`, p(mus), true},
	} {
		f := decode(c.body)
		to, changed := c.e.TeamChange(f)
		if changed != c.changed || (to == nil) != (c.to == nil) || (to != nil && *to != *c.to) {
			t.Errorf("%s: to %v changed %v", c.name, to, changed)
			continue
		}
		next, err := c.e.Apply(f)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if (next.TeamID == nil) != (c.to == nil) || (next.TeamID != nil && *next.TeamID != *c.to) {
			t.Errorf("%s: Apply left team %v", c.name, next.TeamID)
		}
	}
	body := `{"title":"T","timezone":"UTC","starts_at_local":"2027-06-01T19:00","ends_at_local":"2027-06-01T22:00"`
	for _, b := range []string{body + `}`, body + `,"team_id":null}`} {
		e, err := NewEvent("evt_x", "org_x", decode(b))
		if err != nil || e.TeamID != nil {
			t.Errorf("create %s: team %v, err %v", b, e.TeamID, err)
		}
	}
	if e, err := NewEvent("evt_x", "org_x", decode(body+`,"team_id":"team_mus"}`)); err != nil || e.TeamID == nil || *e.TeamID != mus {
		t.Errorf("create with a team: %v, %v", e.TeamID, err)
	}
	var f EventFields
	if err := json.Unmarshal([]byte(`{"team_id":5}`), &f); err == nil {
		t.Error("team_id 5 decoded")
	}
}
