package e2e

// Addendum A, piece T2: teams on the event side. team_id on event create and PATCH, events a
// staff member cannot see answer 404 on every org route inside them, and the org event list
// is filtered by the same rule. Helpers are prefixed "t2" so they never clash with other
// pieces' helpers in this package. Teams are made through T1's routes.

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"sync"
	"testing"
)

// t2Tree is one org with this team tree and these people:
//
//	Toronto (root)              Montreal (root)
//	  Music
//	    Jazz
//	  Sports
//
//	leadTor  lead of Toronto     covers and leads Toronto, Music, Jazz, Sports
//	leadMus  lead of Music       covers and leads Music, Jazz
//	memMus   member of Music     covers Music, Jazz; leads nothing
//	memJazz  member of Jazz      covers Jazz only (a child team: nothing up)
//	memSpo   member of Sports    covers Sports only (a sibling: nothing sideways)
//	free     staff in no team    covers everything (rule 3)
type t2Tree struct {
	base                                            string
	owner                                           evUser
	org                                             evOrg
	tor, mus, jazz, spo, mtl                        string // team ids
	leadTor, leadMus, memMus, memJazz, memSpo, free evUser
	buyer                                           evUser
}

func t2Team(t *testing.T, base, token string, org evOrg, name, parent string) string {
	t.Helper()
	body := map[string]any{"name": name}
	if parent != "" {
		body["parent_team_id"] = parent
	}
	r := do(t, "POST", base+"/api/orgs/"+org.ID+"/teams", token, body)
	if r.Status != 201 {
		t.Fatalf("create team %s: %d %s", name, r.Status, r.Body)
	}
	return r.json(t)["team"].(map[string]any)["id"].(string)
}

func t2Join(t *testing.T, base, token string, org evOrg, team, userID, role string) {
	t.Helper()
	r := do(t, "POST", base+"/api/orgs/"+org.ID+"/teams/"+team+"/members", token,
		map[string]any{"user_id": userID, "role": role})
	if r.Status != 201 {
		t.Fatalf("join team: %d %s", r.Status, r.Body)
	}
}

func t2Staff(t *testing.T, base string, owner evUser, org evOrg) evUser {
	t.Helper()
	u := evNewUser(t, base)
	evAddMember(t, base, owner, org, u, "staff")
	return u
}

func t2NewTree(t *testing.T, base string) *t2Tree {
	t.Helper()
	owner, org := evSetup(t, base)
	tr := &t2Tree{base: base, owner: owner, org: org}
	o := owner.Token
	tr.tor = t2Team(t, base, o, org, "Toronto", "")
	tr.mus = t2Team(t, base, o, org, "Music", tr.tor)
	tr.jazz = t2Team(t, base, o, org, "Jazz", tr.mus)
	tr.spo = t2Team(t, base, o, org, "Sports", tr.tor)
	tr.mtl = t2Team(t, base, o, org, "Montreal", "")
	tr.leadTor, tr.leadMus, tr.memMus = t2Staff(t, base, owner, org), t2Staff(t, base, owner, org), t2Staff(t, base, owner, org)
	tr.memJazz, tr.memSpo, tr.free = t2Staff(t, base, owner, org), t2Staff(t, base, owner, org), t2Staff(t, base, owner, org)
	for _, j := range []struct {
		team string
		u    evUser
		role string
	}{{tr.tor, tr.leadTor, "lead"}, {tr.mus, tr.leadMus, "lead"}, {tr.mus, tr.memMus, "member"},
		{tr.jazz, tr.memJazz, "member"}, {tr.spo, tr.memSpo, "member"}} {
		t2Join(t, base, o, org, j.team, j.u.ID, j.role)
	}
	tr.buyer = evNewUser(t, base)
	return tr
}

// draft creates a draft event in team ("" for none) as the owner and returns its id.
func (tr *t2Tree) draft(t *testing.T, team string) string {
	t.Helper()
	over := map[string]any{}
	if team != "" {
		over["team_id"] = team
	}
	return evCreateEvent(t, tr.base, tr.owner.Token, tr.org, over)["id"].(string)
}

type t2Event struct{ ID, TT, Order, Ticket, Code string }

// event is a published event in team ("" for none) with one ticket type and one paid order
// of one ticket, bought by tr.buyer.
func (tr *t2Tree) event(t *testing.T, team string) t2Event {
	t.Helper()
	id := tr.draft(t, team)
	tt := evCreateTT(t, tr.base, tr.owner.Token, tr.org, id, map[string]any{"price_cents": 1000, "quantity": 50})["id"].(string)
	evPublish(t, tr.base, tr.owner.Token, tr.org, id)
	o, _ := ordCreated(t, ordPost(t, tr.base, tr.buyer.Token, id, ordKey(), ordItems(tt, 1)))
	oid := o["id"].(string)
	if err := rfPay(tr.base, tr.buyer.Token, oid); err != nil {
		t.Fatal(err)
	}
	tk := rfTickets(t, tr.base, tr.buyer.Token, oid)[0]
	return t2Event{ID: id, TT: tt, Order: oid, Ticket: tk.ID, Code: tk.Code}
}

func (tr *t2Tree) ev(id, tail string) string {
	return tr.base + "/api/orgs/" + tr.org.ID + "/events/" + id + tail
}

// read is the owner's view of an event: GET .../events/{id}.
func (tr *t2Tree) read(t *testing.T, id string) map[string]any {
	t.Helper()
	r := do(t, "GET", tr.ev(id, ""), tr.owner.Token, nil)
	if r.Status != 200 {
		t.Fatalf("owner GET event: %d %s", r.Status, r.Body)
	}
	return r.json(t)
}

func (tr *t2Tree) teamOf(t *testing.T, id string) any {
	t.Helper()
	ev := tr.read(t, id)["event"].(map[string]any)
	team, ok := ev["team_id"]
	if !ok {
		t.Fatalf("event object without team_id: %v", ev)
	}
	return team
}

// t2Unknown is a well-formed team id that no team has.
func t2Unknown() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "team_" + hex.EncodeToString(b)
}

// t2Body is a valid event create body with team_id set to team (nil sends JSON null).
func t2Body(team any) map[string]any {
	b := evEventBody(nil)
	b["team_id"] = team
	return b
}

// "Events gain an optional team_id, settable on create and update, and returned on every
// event object." "team_id must be a team of the same org, otherwise 404." "On create, staff in
// teams can set team_id to no team or to any team whose events they would cover. Staff in no
// team can set any team of the org." D13: a team of the org they would not cover is 403.
func TestT2CreateEventWithTeam(t *testing.T) {
	base := baseURL(t)
	tr := t2NewTree(t, base)
	fOwner, fOrg := evSetup(t, base)
	foreign := t2Team(t, base, fOwner.Token, fOrg, "Theirs", "")
	made := 0
	post := func(u evUser, body map[string]any) resp { return do(t, "POST", base+evPath(tr.org), u.Token, body) }
	created := func(u evUser, body map[string]any, want any) {
		t.Helper()
		r := post(u, body)
		if r.Status != 201 {
			t.Fatalf("create with team_id %v: %d %s", body["team_id"], r.Status, r.Body)
		}
		made++
		ev := r.json(t)["event"].(map[string]any)
		if got, ok := ev["team_id"]; !ok || got != want {
			t.Fatalf("created team_id %v (present %v), want %v", got, ok, want)
		}
		if got := tr.teamOf(t, ev["id"].(string)); got != want {
			t.Fatalf("stored team_id %v, want %v", got, want)
		}
	}

	// absent and null both mean no team, for everyone
	for _, u := range []evUser{tr.owner, tr.free, tr.memMus, tr.memJazz, tr.leadTor} {
		created(u, evEventBody(nil), nil)
		created(u, t2Body(nil), nil)
	}
	// staff in teams: any team whose events they would cover (their subtrees)
	for _, c := range []struct {
		u     evUser
		teams []string
	}{
		{tr.memMus, []string{tr.mus, tr.jazz}}, {tr.memJazz, []string{tr.jazz}}, {tr.memSpo, []string{tr.spo}},
		{tr.leadMus, []string{tr.mus, tr.jazz}}, {tr.leadTor, []string{tr.tor, tr.mus, tr.jazz, tr.spo}},
		// staff in no team and owners: any team of the org
		{tr.free, []string{tr.tor, tr.mus, tr.jazz, tr.spo, tr.mtl}}, {tr.owner, []string{tr.tor, tr.jazz, tr.mtl}},
	} {
		for _, team := range c.teams {
			created(c.u, t2Body(team), team)
		}
	}
	// a team of the org they would not cover: 403 (D13), never up or sideways
	for _, c := range []struct {
		u     evUser
		teams []string
	}{
		{tr.memMus, []string{tr.tor, tr.spo, tr.mtl}}, {tr.memJazz, []string{tr.mus, tr.tor}},
		{tr.memSpo, []string{tr.mus, tr.tor}}, {tr.leadMus, []string{tr.tor, tr.spo, tr.mtl}}, {tr.leadTor, []string{tr.mtl}},
	} {
		for _, team := range c.teams {
			expectErr(t, post(c.u, t2Body(team)), 403, "forbidden")
		}
	}
	// not a team of this org: 404 for everyone, before any 403
	for _, u := range []evUser{tr.owner, tr.free, tr.memMus, tr.leadTor} {
		for _, bad := range []string{"team_nope", t2Unknown(), foreign, fOrg.ID} {
			expectErr(t, post(u, t2Body(bad)), 404, "not_found")
		}
	}
	// the wrong JSON type is 400
	for _, bad := range []any{5, true, map[string]any{}, []any{tr.mus}} {
		expectErr(t, post(tr.owner, t2Body(bad)), 400, "validation_error")
		expectErr(t, post(tr.memMus, t2Body(bad)), 400, "validation_error")
	}
	// error order: 404, then 403, then 400
	bad := func(team any) map[string]any { b := t2Body(team); b["title"] = ""; return b }
	expectErr(t, post(tr.memMus, bad(foreign)), 404, "not_found")
	expectErr(t, post(tr.owner, bad(t2Unknown())), 404, "not_found")
	expectErr(t, post(tr.memMus, bad(tr.tor)), 403, "forbidden")
	expectErr(t, post(tr.memMus, bad(tr.mus)), 400, "validation_error")
	expectErr(t, post(tr.free, bad(tr.mtl)), 400, "validation_error")

	// nothing was created by a refusal
	all, _ := evItems(t, base, evPath(tr.org)+"?limit=100", tr.owner.Token)
	if len(all) != made {
		t.Fatalf("%d events in the org, %d created", len(all), made)
	}
}

// "Changing an existing event's team_id needs one of these: the org owner role, or leading the
// event's current team and the new team. Leads can't move an event to no team. Anyone else gets
// 403 if they can see the event." D14: only an owner gives a no-team event a team. Wren 1:11:
// "team_id": null moves to no team; a body without team_id leaves the team unchanged.
func TestT2MoveEventBetweenTeams(t *testing.T) {
	base := baseURL(t)
	tr := t2NewTree(t, base)
	fOwner, fOrg := evSetup(t, base)
	foreign := t2Team(t, base, fOwner.Token, fOrg, "Theirs", "")
	eNone, eTor, eMus, eMtl := tr.draft(t, ""), tr.draft(t, tr.tor), tr.draft(t, tr.mus), tr.draft(t, tr.mtl)

	patch := func(u evUser, id string, body map[string]any) resp {
		return do(t, "PATCH", tr.ev(id, ""), u.Token, body)
	}
	move := func(u evUser, id string, team any) resp { return patch(u, id, map[string]any{"team_id": team}) }
	moved := func(u evUser, id string, team any) {
		t.Helper()
		r := move(u, id, team)
		if r.Status != 200 {
			t.Fatalf("move %s to %v: %d %s", id, team, r.Status, r.Body)
		}
		if got := r.json(t)["event"].(map[string]any)["team_id"]; got != team {
			t.Fatalf("PATCH answered team_id %v, want %v", got, team)
		}
		if got := tr.teamOf(t, id); got != team {
			t.Fatalf("stored team_id %v, want %v", got, team)
		}
	}
	refused := func(u evUser, id string, team any, status int, code string) {
		t.Helper()
		before := tr.teamOf(t, id)
		expectErr(t, move(u, id, team), status, code)
		if got := tr.teamOf(t, id); got != before {
			t.Fatalf("a refused move changed team_id from %v to %v", before, got)
		}
	}

	// leading the current team and the new team
	moved(tr.leadTor, eMus, tr.spo)
	moved(tr.leadTor, eMus, tr.jazz) // two levels down
	moved(tr.leadTor, eMus, tr.mus)
	moved(tr.leadTor, eTor, tr.jazz)
	moved(tr.leadTor, eTor, tr.tor)
	moved(tr.leadMus, eMus, tr.jazz)
	moved(tr.leadMus, eMus, tr.mus)
	// leads can't move an event to no team
	refused(tr.leadTor, eMus, nil, 403, "forbidden")
	refused(tr.leadMus, eMus, nil, 403, "forbidden")
	// leading only one side
	refused(tr.leadMus, eMus, tr.tor, 403, "forbidden")
	refused(tr.leadMus, eMus, tr.spo, 403, "forbidden")
	refused(tr.leadTor, eMus, tr.mtl, 403, "forbidden")
	// nobody leads an event with no team: only the owner gives it one (D14)
	for _, u := range []evUser{tr.leadTor, tr.leadMus, tr.memMus, tr.free} {
		refused(u, eNone, tr.mus, 403, "forbidden")
	}
	// members and staff in no team see the event but cannot move it
	refused(tr.memMus, eMus, tr.jazz, 403, "forbidden")
	refused(tr.memMus, eMus, nil, 403, "forbidden")
	refused(tr.free, eMus, tr.spo, 403, "forbidden")
	refused(tr.free, eMus, nil, 403, "forbidden")
	// an event they cannot see is 404, whatever they ask
	refused(tr.leadMus, eTor, tr.mus, 404, "not_found")
	refused(tr.leadMus, eMtl, nil, 404, "not_found")
	refused(tr.memMus, eMtl, tr.mus, 404, "not_found")
	refused(tr.memSpo, eMus, tr.spo, 404, "not_found")
	refused(tr.memJazz, eMus, tr.jazz, 404, "not_found")
	// not a team of this org: 404, before the 403 for those who may not move
	for _, u := range []evUser{tr.owner, tr.leadTor, tr.memMus, tr.free} {
		refused(u, eMus, foreign, 404, "not_found")
		refused(u, eMus, t2Unknown(), 404, "not_found")
		refused(u, eMus, "team_nope", 404, "not_found")
	}
	refused(tr.owner, eMus, 5, 400, "validation_error")
	// error order: 403 before 400; an allowed move with a bad field is 400 and moves nothing
	before := tr.read(t, eMus)["event"].(map[string]any)
	expectErr(t, patch(tr.memMus, eMus, map[string]any{"team_id": tr.spo, "title": ""}), 403, "forbidden")
	expectErr(t, patch(tr.leadTor, eMus, map[string]any{"team_id": tr.spo, "title": ""}), 400, "validation_error")
	if after := tr.read(t, eMus)["event"].(map[string]any); after["team_id"] != tr.mus || after["title"] != before["title"] {
		t.Fatalf("refused PATCH changed the event: %v", after)
	}

	// absent: other fields stay editable by anyone who sees the event, and the team stays
	for _, c := range []struct {
		u    evUser
		id   string
		team any
	}{{tr.memMus, eMus, tr.mus}, {tr.free, eMus, tr.mus}, {tr.memMus, eNone, nil}, {tr.leadMus, eNone, nil}} {
		r := patch(c.u, c.id, map[string]any{"title": "Retitled"})
		if r.Status != 200 {
			t.Fatalf("PATCH without team_id: %d %s", r.Status, r.Body)
		}
		if ev := r.json(t)["event"].(map[string]any); ev["team_id"] != c.team || ev["title"] != "Retitled" {
			t.Fatalf("PATCH without team_id: %v", ev)
		}
	}
	// sending the team the event already has is not a change: no team permission needed
	if r := patch(tr.memMus, eMus, map[string]any{"team_id": tr.mus, "title": "Same team"}); r.Status != 200 {
		t.Fatalf("PATCH with the current team: %d %s", r.Status, r.Body)
	}
	if r := patch(tr.free, eNone, map[string]any{"team_id": nil, "description": "still none"}); r.Status != 200 {
		t.Fatalf("PATCH with the current null team: %d %s", r.Status, r.Body)
	}

	// the owner moves anything anywhere, and to and from no team
	moved(tr.owner, eMus, tr.mtl)
	expectErr(t, do(t, "GET", tr.ev(eMus, ""), tr.memMus.Token, nil), 404, "not_found") // it left their subtree
	moved(tr.owner, eMus, nil)
	if r := do(t, "GET", tr.ev(eMus, ""), tr.memSpo.Token, nil); r.Status != 200 {
		t.Fatalf("no team is covered by everyone: %d", r.Status)
	}
	moved(tr.owner, eNone, tr.jazz)
	if r := do(t, "GET", tr.ev(eNone, ""), tr.memMus.Token, nil); r.Status != 200 { // down the tree
		t.Fatalf("Jazz is under Music: %d", r.Status)
	}
	expectErr(t, do(t, "GET", tr.ev(eNone, ""), tr.memSpo.Token, nil), 404, "not_found")

	// a cancelled event cannot be edited, its team included (409 after 404, 403 and 400)
	if r := do(t, "POST", tr.ev(eTor, "/cancel"), tr.owner.Token, nil); r.Status != 200 {
		t.Fatalf("cancel: %d %s", r.Status, r.Body)
	}
	refused(tr.owner, eTor, tr.mtl, 409, "event_cancelled")
	refused(tr.owner, eTor, foreign, 404, "not_found")
	refused(tr.memMus, eTor, tr.mus, 404, "not_found")
	refused(tr.leadMus, eTor, tr.mus, 404, "not_found")
}

// t2Route is one org route inside an event: method, path tail and body.
type t2Route struct {
	method, tail string
	body         any    // JSON body, or nil
	upload       string // "csv" or "png": a multipart file body instead
}

func (tr *t2Tree) routes(e t2Event) []t2Route {
	return []t2Route{
		{method: "GET", tail: ""},
		{method: "PATCH", tail: "", body: map[string]any{"title": "Changed"}},
		{method: "PATCH", tail: "", body: map[string]any{"title": ""}}, // 404 beats 400
		{method: "PATCH", tail: "", body: map[string]any{"team_id": nil}},
		{method: "POST", tail: "/publish"},
		{method: "POST", tail: "/cancel"}, // owner only: 404 beats 403
		{method: "POST", tail: "/ticket-types", body: map[string]any{"name": "New", "price_cents": 100, "quantity": 5}},
		{method: "POST", tail: "/ticket-types", body: map[string]any{}},
		{method: "PATCH", tail: "/ticket-types/" + e.TT, body: map[string]any{"name": "Renamed"}},
		{method: "PATCH", tail: "/ticket-types/" + e.TT, body: map[string]any{"quantity": 0}},
		{method: "POST", tail: "/check-in", body: map[string]any{"code": e.Code}},
		{method: "POST", tail: "/check-in", body: map[string]any{}},
		{method: "GET", tail: "/attendees"},
		{method: "GET", tail: "/attendees?q=e2e&limit=0"},
		{method: "GET", tail: "/attendees.csv"},
		{method: "POST", tail: "/attendees/import", upload: "csv"},
		{method: "POST", tail: "/attendees/import", body: "not multipart"},
		{method: "PUT", tail: "/cover", upload: "png"},
		{method: "PUT", tail: "/cover", body: "not multipart"},
	}
}

func (tr *t2Tree) call(t *testing.T, u evUser, id string, rt t2Route) resp {
	t.Helper()
	switch rt.upload {
	case "csv":
		return p10Upload(t, tr.ev(id, rt.tail), u.Token, []byte("email,name,ticket_type\nt2-import@example.com,T2,General\n"))
	case "png":
		return coverPut(t, tr.ev(id, rt.tail), u.Token, "c.png", "image/png", coverPNG)
	}
	return do(t, rt.method, tr.ev(id, rt.tail), u.Token, rt.body)
}

// Rule 8: "Events a staff member can't see are 404 for them, not 403, on every route that takes
// an event or something inside it (... check-in, attendees, CSV, covers)." Rule 7: "Access
// never flows up or sideways." Staff in a sibling team, a child team, the parent team and
// another root, members and leads alike.
func TestT2HiddenEventsAre404OnEveryOrgRoute(t *testing.T) {
	base := baseURL(t)
	tr := t2NewTree(t, base)
	eTor, eMus, eMtl := tr.event(t, tr.tor), tr.event(t, tr.mus), tr.event(t, tr.mtl)
	draft := tr.draft(t, tr.mus)
	evCreateTT(t, base, tr.owner.Token, tr.org, draft, nil)

	for _, c := range []struct {
		u   evUser
		e   t2Event
		why string
	}{
		{tr.memSpo, eMus, "sibling team"}, {tr.memJazz, eMus, "child team"}, {tr.memMus, eTor, "parent team"},
		{tr.leadMus, eTor, "a lead, parent team"}, {tr.memMus, eMtl, "another root"}, {tr.leadTor, eMtl, "a lead, another root"},
	} {
		for _, rt := range tr.routes(c.e) {
			r := tr.call(t, c.u, c.e.ID, rt)
			if r.Status != 404 || r.errCode(t) != "not_found" {
				t.Fatalf("%s: %s %s: %d %s, want 404 not_found", c.why, rt.method, rt.tail, r.Status, r.Body)
			}
		}
	}
	for _, u := range []evUser{tr.memSpo, tr.memJazz} {
		expectErr(t, do(t, "POST", tr.ev(draft, "/publish"), u.Token, nil), 404, "not_found")
	}

	// nothing changed
	if st := tr.read(t, draft)["event"].(map[string]any)["status"]; st != "draft" {
		t.Fatalf("hidden draft was published: %v", st)
	}
	for _, e := range []t2Event{eTor, eMus, eMtl} {
		d := tr.read(t, e.ID)
		ev, tts := d["event"].(map[string]any), d["ticket_types"].([]any)
		if ev["title"] != "Show" || ev["status"] != "published" || ev["cover_url"] != nil || ev["team_id"] == nil {
			t.Fatalf("hidden event changed: %v", ev)
		}
		if len(tts) != 1 || tts[0].(map[string]any)["name"] != "General" || tts[0].(map[string]any)["quantity"] != float64(50) {
			t.Fatalf("hidden event's ticket types changed: %v", tts)
		}
		att, _ := evItems(t, base, "/api/orgs/"+tr.org.ID+"/events/"+e.ID+"/attendees", tr.owner.Token)
		if len(att) != 1 || att[0]["status"] != "valid" {
			t.Fatalf("hidden event's attendees changed: %v", att)
		}
	}
}

// Rules 4 and 6: staff in teams see and manage the events they cover, as before: their team's
// subtree and events with no team. Owner-only routes stay owner-only (403 once visible).
func TestT2CoveredEventsWorkAsBefore(t *testing.T) {
	base := baseURL(t)
	tr := t2NewTree(t, base)
	for _, c := range []struct {
		u evUser
		e t2Event
	}{{tr.memMus, tr.event(t, tr.jazz)}, {tr.memMus, tr.event(t, "")}, {tr.leadTor, tr.event(t, tr.mus)}, {tr.memJazz, tr.event(t, tr.jazz)}} {
		for _, x := range []struct {
			rt   t2Route
			want int
		}{
			{t2Route{method: "GET", tail: ""}, 200},
			{t2Route{method: "PATCH", tail: "", body: map[string]any{"description": "by team staff"}}, 200},
			{t2Route{method: "POST", tail: "/attendees/import", upload: "csv"}, 200},
			{t2Route{method: "POST", tail: "/ticket-types", body: map[string]any{"name": "VIP", "price_cents": 100, "quantity": 5}}, 201},
			{t2Route{method: "PATCH", tail: "/ticket-types/" + c.e.TT, body: map[string]any{"name": "Renamed"}}, 200},
			{t2Route{method: "POST", tail: "/publish"}, 200},
			{t2Route{method: "POST", tail: "/check-in", body: map[string]any{"code": c.e.Code}}, 200},
			{t2Route{method: "GET", tail: "/attendees"}, 200},
			{t2Route{method: "GET", tail: "/attendees.csv"}, 200},
			{t2Route{method: "PUT", tail: "/cover", upload: "png"}, 200},
		} {
			if r := tr.call(t, c.u, c.e.ID, x.rt); r.Status != x.want {
				t.Fatalf("%s %s on a covered event: %d %s, want %d", x.rt.method, x.rt.tail, r.Status, r.Body, x.want)
			}
		}
		expectErr(t, do(t, "POST", tr.ev(c.e.ID, "/cancel"), c.u.Token, nil), 403, "forbidden") // owner only, as before
	}
}

// Rule 8: "Event lists ... are all filtered by the same rule." Paging a filtered list never
// leaks a hidden event and never ends early.
func TestT2OrgEventListIsFiltered(t *testing.T) {
	base := baseURL(t)
	tr := t2NewTree(t, base)
	ids := map[string]string{}
	for _, k := range []string{"none", "tor", "mus", "jazz", "spo", "mtl", "none2", "mus2"} {
		team := map[string]string{"tor": tr.tor, "mus": tr.mus, "mus2": tr.mus, "jazz": tr.jazz, "spo": tr.spo, "mtl": tr.mtl}[k]
		ids[k] = tr.draft(t, team)
	}
	for _, k := range []string{"mus", "tor"} { // statuses do not matter to the filter
		evCreateTT(t, base, tr.owner.Token, tr.org, ids[k], nil)
		evPublish(t, base, tr.owner.Token, tr.org, ids[k])
	}
	everything := "none tor mus jazz spo mtl none2 mus2"
	for _, c := range []struct {
		u    evUser
		keys string
	}{
		{tr.owner, everything}, {tr.free, everything}, {tr.leadTor, "none tor mus jazz spo none2 mus2"},
		{tr.leadMus, "none mus jazz none2 mus2"}, {tr.memMus, "none mus jazz none2 mus2"}, {tr.memJazz, "none jazz none2"},
		{tr.memSpo, "none spo none2"},
	} {
		var want []string
		for _, k := range splitWords(c.keys) {
			want = append(want, ids[k])
		}
		slices.Sort(want)
		got, _ := evItems(t, base, evPath(tr.org)+"?limit=100", c.u.Token)
		gotIDs := evIDs(got)
		slices.Sort(gotIDs)
		if !slices.Equal(gotIDs, want) {
			t.Fatalf("list for %q: got %v, want %v", c.keys, gotIDs, want)
		}
		// page by 2: full pages until the last, oldest first, nothing hidden
		var paged []string
		path := evPath(tr.org) + "?limit=2"
		for {
			items, next := evItems(t, base, path, c.u.Token)
			paged = append(paged, evIDs(items)...)
			if next == nil {
				break
			}
			if len(items) != 2 {
				t.Fatalf("a page with a next_cursor has %d items", len(items))
			}
			path = evPath(tr.org) + "?limit=2&cursor=" + evQ(next.(string))
		}
		if !slices.Equal(paged, evIDs(got)) {
			t.Fatalf("paged %v, listed %v", paged, evIDs(got))
		}
	}
}

func splitWords(s string) []string {
	var out []string
	w := ""
	for _, r := range s + " " {
		if r == ' ' {
			if w != "" {
				out = append(out, w)
			}
			w = ""
			continue
		}
		w += string(r)
	}
	return out
}

// Rule 2: owners keep full access, in a team or not. Rule 3: staff in no team keep access to
// every event.
func TestT2OwnersAndTeamlessStaffUnaffected(t *testing.T) {
	base := baseURL(t)
	tr := t2NewTree(t, base)
	t2Join(t, base, tr.owner.Token, tr.org, tr.jazz, tr.owner.ID, "member") // an owner in a team
	evs := []t2Event{tr.event(t, ""), tr.event(t, tr.tor), tr.event(t, tr.spo), tr.event(t, tr.mtl)}
	for _, u := range []evUser{tr.owner, tr.free} {
		for _, e := range evs {
			for _, rt := range []t2Route{{method: "GET", tail: ""}, {method: "GET", tail: "/attendees"}, {method: "GET", tail: "/attendees.csv"},
				{method: "PATCH", tail: "", body: map[string]any{"description": "full access"}}} {
				if r := tr.call(t, u, e.ID, rt); r.Status != 200 {
					t.Fatalf("%s %s: %d %s", rt.method, rt.tail, r.Status, r.Body)
				}
			}
		}
		items, _ := evItems(t, base, evPath(tr.org), u.Token)
		if len(items) != len(evs) {
			t.Fatalf("list has %d of %d events", len(items), len(evs))
		}
	}
	if r := do(t, "POST", tr.ev(evs[3].ID, "/cancel"), tr.free.Token, nil); r.Status != 403 {
		t.Fatalf("teamless staff cancel: %d, want 403 as before", r.Status)
	}
	if r := do(t, "POST", tr.ev(evs[3].ID, "/cancel"), tr.owner.Token, nil); r.Status != 200 {
		t.Fatalf("owner in a team cancels an event outside it: %d %s", r.Status, r.Body)
	}
	if r := do(t, "PATCH", tr.ev(evs[2].ID, ""), tr.owner.Token, map[string]any{"team_id": tr.mtl}); r.Status != 200 {
		t.Fatalf("owner in a team moves an event outside it: %d %s", r.Status, r.Body)
	}
}

// Rule 9: "Public routes, and buyers' access to their own orders and tickets, are not affected
// by teams." Public event list and detail, the cover image, the waitlist, a buyer's own orders.
func TestT2PublicRoutesUnaffected(t *testing.T) {
	base := baseURL(t)
	tr := t2NewTree(t, base)
	e := tr.event(t, tr.mtl)
	if r := coverPut(t, tr.ev(e.ID, "/cover"), tr.owner.Token, "c.png", "image/png", coverPNG); r.Status != 200 {
		t.Fatalf("owner cover: %d %s", r.Status, r.Body)
	}
	last := evCreateTT(t, base, tr.owner.Token, tr.org, e.ID, map[string]any{"name": "Last", "price_cents": 1000, "quantity": 1})["id"].(string)
	o, _ := ordCreated(t, ordPost(t, base, tr.buyer.Token, e.ID, ordKey(), ordItems(last, 1)))
	if err := rfPay(base, tr.buyer.Token, o["id"].(string)); err != nil {
		t.Fatal(err)
	}
	u := tr.memMus // cannot see e as staff
	expectErr(t, do(t, "GET", tr.ev(e.ID, ""), u.Token, nil), 404, "not_found")
	for _, tok := range []string{"", u.Token} {
		r := do(t, "GET", base+"/api/events/"+e.ID, tok, nil)
		if r.Status != 200 || r.json(t)["event"].(map[string]any)["team_id"] != tr.mtl {
			t.Fatalf("public detail: %d %s", r.Status, r.Body)
		}
		if r := do(t, "GET", base+"/api/events/"+e.ID+"/cover", tok, nil); r.Status != 200 {
			t.Fatalf("public cover: %d", r.Status)
		}
	}
	pub, _ := evItems(t, base, "/api/events?org="+evQ(tr.org.Slug), "")
	if len(pub) != 1 || pub[0]["id"] != e.ID {
		t.Fatalf("public list: %v", pub)
	}
	wl := base + wlPath(e.ID, last, "")
	if p := wlPosition(t, do(t, "POST", wl, u.Token, nil), 201); p != 1 {
		t.Fatalf("waitlist position %d", p)
	}
	if p := wlPosition(t, do(t, "GET", wl+"/me", u.Token, nil), 200); p != 1 {
		t.Fatalf("waitlist me %d", p)
	}
	if r := do(t, "DELETE", wl, u.Token, nil); r.Status != 204 {
		t.Fatalf("waitlist leave: %d", r.Status)
	}
	// team staff buying a ticket to an event they cannot see as staff
	mine, _ := ordCreated(t, ordPost(t, base, u.Token, e.ID, ordKey(), ordItems(e.TT, 1)))
	if r := do(t, "GET", base+"/api/orders/"+mine["id"].(string), u.Token, nil); r.Status != 200 {
		t.Fatalf("own order: %d", r.Status)
	}
	if r := do(t, "GET", base+"/api/orders/"+e.Order, tr.buyer.Token, nil); r.Status != 200 {
		t.Fatalf("buyer's own order: %d", r.Status)
	}
}

// T1 brief: "An event inserted into that team concurrently either commits first (delete then
// sees it: 409) or fails its FK after the delete: T2 maps that to 404." The same holds for a
// move. Each round fires n moves of n events into one team, n creates into it and its DELETE
// at once (n is 1 or 20, so both sides win some rounds): either the delete wins (204, every
// move and create 404, nothing moved) or it sees a moved or created event (409), and every
// event is in the target team exactly when its move answered 200. Never a 500.
func TestT2MovesAndCreatesRacingATeamDelete(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	tr := &t2Tree{base: base, owner: owner, org: org}
	home := t2Team(t, base, owner.Token, org, "Home", "")
	sawDelete, sawMove := 0, 0
	for round := 0; round < 16; round++ {
		n := 1
		if round%4 == 3 {
			n = 20
		}
		target := t2Team(t, base, owner.Token, org, fmt.Sprintf("Racy %d", round), "")
		evIDs := make([]string, n)
		for i := range evIDs {
			evIDs[i] = tr.draft(t, home)
		}
		moves, created := make([]resp, n), make([]resp, n)
		errs := make([]error, 2*n+1)
		var del resp
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				moves[i], errs[i] = ordSend("PATCH", tr.ev(evIDs[i], ""), owner.Token, "", map[string]any{"team_id": target})
			}()
			go func() {
				defer wg.Done()
				<-start
				created[i], errs[n+i] = ordSend("POST", base+evPath(org), owner.Token, "", t2Body(target))
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			del, errs[2*n] = ordSend("DELETE", base+"/api/orgs/"+org.ID+"/teams/"+target, owner.Token, "", nil)
		}()
		close(start)
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		ok := 0
		for i := 0; i < n; i++ {
			for _, r := range []resp{moves[i], created[i]} {
				switch r.Status {
				case 200, 201:
					ok++
				case 404:
					expectErr(t, r, 404, "not_found")
				default:
					t.Fatalf("round %d: %d %s", round, r.Status, r.Body)
				}
			}
			want := any(home)
			if moves[i].Status == 200 {
				want = target
			}
			if got := tr.teamOf(t, evIDs[i]); got != want {
				t.Fatalf("round %d: event in %v, its move answered %d", round, got, moves[i].Status)
			}
		}
		switch {
		case del.Status == 204 && ok == 0:
			sawDelete++
		case del.Status == 409 && ok > 0:
			sawMove++
			expectErr(t, del, 409, "team_not_empty")
		default:
			t.Fatalf("round %d: delete %d %s with %d moves or creates through", round, del.Status, del.Body, ok)
		}
	}
	t.Logf("rounds the delete won: %d; rounds a move or create won: %d", sawDelete, sawMove)
}
