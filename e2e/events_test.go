package e2e

// Piece 3: "API: events and ticket types" (create, list, detail, PATCH, publish, ticket
// types, public routes, time zones and DST). Cancelling is piece 8; the cancelled-event
// tests put the event in that state directly.

import (
	"fmt"
	"regexp"
	"slices"
	"sync"
	"testing"
)

var evTS = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$`)

func TestEventCreateIsDraftWithLocalAndUTCTimes(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	r := do(t, "POST", base+evPath(org), owner.Token, evEventBody(map[string]any{"title": "Gig", "description": "d"}))
	if r.Status != 201 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	e := r.json(t)["event"].(map[string]any)
	want := map[string]any{"title": "Gig", "description": "d", "timezone": "America/Toronto", "status": "draft",
		"starts_at_local": "2027-06-01T19:00", "ends_at_local": "2027-06-01T22:00", "org_id": org.ID,
		"starts_at": "2027-06-01T23:00:00.000Z", "ends_at": "2027-06-02T02:00:00.000Z", "cover_url": nil}
	for k, v := range want {
		if e[k] != v {
			t.Errorf("%s = %v, want %v", k, e[k], v)
		}
	}
	if id, _ := e["id"].(string); id == "" {
		t.Fatalf("id: %v", e["id"])
	}
	if !evTS.MatchString(fmt.Sprint(e["created_at"])) {
		t.Fatalf("created_at %v", e["created_at"])
	}
	if _, ok := e["cover_url"]; !ok {
		t.Fatal("cover_url missing")
	}

	// Winter offset, and seconds are accepted.
	w := evCreateEvent(t, base, owner.Token, org, map[string]any{"starts_at_local": "2027-01-15T19:00:30", "ends_at_local": "2027-01-15T20:00"})
	if w["starts_at"] != "2027-01-16T00:00:30.000Z" || w["starts_at_local"] != "2027-01-15T19:00:30" {
		t.Fatalf("winter: %v %v", w["starts_at"], w["starts_at_local"])
	}
	// Description is optional.
	d := evCreateEvent(t, base, owner.Token, org, map[string]any{"description": nil})
	if d["description"] != "" {
		t.Fatalf("description %v", d["description"])
	}
}

func TestEventDST(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	// A wall-clock time skipped by the jump forward is invalid, in either field.
	for _, f := range []string{"starts_at_local", "ends_at_local"} {
		b := evEventBody(map[string]any{"starts_at_local": "2027-03-14T01:00", "ends_at_local": "2027-03-14T05:00", f: "2027-03-14T02:30"})
		expectErr(t, do(t, "POST", base+evPath(org), owner.Token, b), 400, "invalid_local_time")
	}
	// A time that occurs twice resolves to the earlier occurrence.
	e := evCreateEvent(t, base, owner.Token, org, map[string]any{"starts_at_local": "2027-11-07T01:30", "ends_at_local": "2027-11-07T03:00"})
	if e["starts_at"] != "2027-11-07T05:30:00.000Z" || e["ends_at"] != "2027-11-07T08:00:00.000Z" {
		t.Fatalf("toronto fold: %v %v", e["starts_at"], e["ends_at"])
	}
	// Go's time.Date picks the later one here (GMT): the earlier is BST.
	e = evCreateEvent(t, base, owner.Token, org, map[string]any{"timezone": "Europe/London",
		"starts_at_local": "2027-10-31T01:30", "ends_at_local": "2027-10-31T03:00"})
	if e["starts_at"] != "2027-10-31T00:30:00.000Z" {
		t.Fatalf("london fold: %v", e["starts_at"])
	}
}

func TestEventCreateValidation(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	bad := []map[string]any{
		{},
		evEventBody(map[string]any{"timezone": "Mars/Olympus"}),
		evEventBody(map[string]any{"timezone": "Local"}),
		evEventBody(map[string]any{"timezone": ""}),
		evEventBody(map[string]any{"timezone": nil}),
		evEventBody(map[string]any{"title": ""}),
		evEventBody(map[string]any{"title": nil}),
		evEventBody(map[string]any{"title": 5}),
		evEventBody(map[string]any{"starts_at_local": "nope"}),
		evEventBody(map[string]any{"starts_at_local": nil}),
		evEventBody(map[string]any{"ends_at_local": nil}),
		evEventBody(map[string]any{"starts_at_local": "2027-06-01T19:00Z"}),
		evEventBody(map[string]any{"starts_at_local": "2027-06-01T19:00-04:00"}),
		evEventBody(map[string]any{"starts_at_local": "2027-06-01"}),
		evEventBody(map[string]any{"starts_at_local": "2027-02-30T19:00"}),
		evEventBody(map[string]any{"ends_at_local": "2027-06-01T19:00"}), // equal
		evEventBody(map[string]any{"ends_at_local": "2027-06-01T18:00"}), // before
		evEventBody(map[string]any{"status": "published"}),
		evEventBody(map[string]any{"org_id": "org_x"}),
	}
	for i, b := range bad {
		r := do(t, "POST", base+evPath(org), owner.Token, b)
		if r.Status != 400 || r.errCode(t) != "validation_error" {
			t.Errorf("case %d %v: %d %s", i, b, r.Status, r.Body)
		}
	}
	expectErr(t, do(t, "POST", base+evPath(org), owner.Token, "{not json"), 400, "validation_error")
}

func TestEventPatchChangesOnlySentFields(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	e := evCreateEvent(t, base, owner.Token, org, map[string]any{"title": "Old", "description": "keep me"})
	p := base + evPath(org, e["id"].(string))

	r := do(t, "PATCH", p, owner.Token, map[string]any{"title": "New"})
	if r.Status != 200 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	got := r.json(t)["event"].(map[string]any)
	for k, v := range e {
		if k == "title" {
			continue
		}
		if got[k] != v {
			t.Errorf("%s changed: %v -> %v", k, v, got[k])
		}
	}
	if got["title"] != "New" {
		t.Fatalf("title %v", got["title"])
	}

	// Changing the timezone keeps the local times and recomputes UTC.
	got = do(t, "PATCH", p, owner.Token, map[string]any{"timezone": "Europe/London"}).json(t)["event"].(map[string]any)
	if got["starts_at_local"] != "2027-06-01T19:00" || got["starts_at"] != "2027-06-01T18:00:00.000Z" || got["ends_at"] != "2027-06-01T21:00:00.000Z" {
		t.Fatalf("timezone patch: %v", got)
	}
	// Changing one local time recomputes that instant only.
	got = do(t, "PATCH", p, owner.Token, map[string]any{"ends_at_local": "2027-06-01T23:30"}).json(t)["event"].(map[string]any)
	if got["starts_at"] != "2027-06-01T18:00:00.000Z" || got["ends_at"] != "2027-06-01T22:30:00.000Z" {
		t.Fatalf("end patch: %v", got)
	}
	// An empty patch changes nothing.
	same := do(t, "PATCH", p, owner.Token, map[string]any{}).json(t)["event"].(map[string]any)
	if fmt.Sprint(same) != fmt.Sprint(got) {
		t.Fatalf("empty patch changed %v -> %v", got, same)
	}

	// Status, org and id are not patchable; times are revalidated.
	expectErr(t, do(t, "PATCH", p, owner.Token, map[string]any{"status": "published"}), 400, "validation_error")
	expectErr(t, do(t, "PATCH", p, owner.Token, map[string]any{"org_id": "org_x"}), 400, "validation_error")
	expectErr(t, do(t, "PATCH", p, owner.Token, map[string]any{"id": "evt_x"}), 400, "validation_error")
	expectErr(t, do(t, "PATCH", p, owner.Token, map[string]any{"timezone": "America/Toronto", "starts_at_local": "2027-03-14T02:30"}), 400, "invalid_local_time")
	expectErr(t, do(t, "PATCH", p, owner.Token, map[string]any{"ends_at_local": "2020-01-01T00:00"}), 400, "validation_error")
	expectErr(t, do(t, "PATCH", p, owner.Token, map[string]any{"timezone": "Nope/Zone"}), 400, "validation_error")
	expectErr(t, do(t, "PATCH", p, owner.Token, map[string]any{"title": nil}), 400, "validation_error")
	expectErr(t, do(t, "PATCH", p, owner.Token, map[string]any{"title": ""}), 400, "validation_error")
	final := do(t, "GET", p, owner.Token, nil).json(t)["event"].(map[string]any)
	if fmt.Sprint(final) != fmt.Sprint(got) {
		t.Fatalf("failed patches changed the event: %v -> %v", got, final)
	}
}

func TestEventListAndDetail(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	a := evCreateEvent(t, base, owner.Token, org, map[string]any{"title": "A"})
	b := evCreateEvent(t, base, owner.Token, org, map[string]any{"title": "B"})
	tt1 := evCreateTT(t, base, owner.Token, org, b["id"].(string), map[string]any{"name": "One"})
	tt2 := evCreateTT(t, base, owner.Token, org, b["id"].(string), map[string]any{"name": "Two"})
	evPublish(t, base, owner.Token, org, b["id"].(string))
	c := evCreateEvent(t, base, owner.Token, org, map[string]any{"title": "C"})

	// Every status, oldest first, paginated.
	items, next := evItems(t, base, evPath(org), owner.Token)
	if got := evIDs(items); !slices.Equal(got, []string{a["id"].(string), b["id"].(string), c["id"].(string)}) || next != nil {
		t.Fatalf("list: %v next %v", got, next)
	}
	if items[1]["status"] != "published" || items[0]["status"] != "draft" {
		t.Fatalf("statuses: %v", items)
	}
	page1, next := evItems(t, base, evPath(org)+"?limit=2", owner.Token)
	if len(page1) != 2 || next == nil {
		t.Fatalf("page 1: %d %v", len(page1), next)
	}
	page2, next := evItems(t, base, evPath(org)+"?limit=2&cursor="+evQ(next.(string)), owner.Token)
	if got := evIDs(page2); !slices.Equal(got, []string{c["id"].(string)}) || next != nil {
		t.Fatalf("page 2: %v %v", got, next)
	}
	expectErr(t, do(t, "GET", base+evPath(org)+"?limit=0", owner.Token, nil), 400, "validation_error")
	expectErr(t, do(t, "GET", base+evPath(org)+"?cursor=abc", owner.Token, nil), 400, "validation_error")

	// Detail: {event, ticket_types}, oldest first, any status.
	r := do(t, "GET", base+evPath(org, b["id"].(string)), owner.Token, nil)
	if r.Status != 200 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	m := r.json(t)
	if m["event"].(map[string]any)["id"] != b["id"] {
		t.Fatalf("detail event %v", m["event"])
	}
	tts := m["ticket_types"].([]any)
	if len(tts) != 2 || tts[0].(map[string]any)["id"] != tt1["id"] || tts[1].(map[string]any)["id"] != tt2["id"] {
		t.Fatalf("ticket types %v", tts)
	}
	m = do(t, "GET", base+evPath(org, a["id"].(string)), owner.Token, nil).json(t)
	if tts, ok := m["ticket_types"].([]any); !ok || len(tts) != 0 {
		t.Fatalf("draft without ticket types: %v", m["ticket_types"])
	}
	expectErr(t, do(t, "GET", base+evPath(org, "evt_nope"), owner.Token, nil), 404, "not_found")
	expectErr(t, do(t, "GET", base+evPath(org, "NOT-AN-ID"), owner.Token, nil), 404, "not_found")
}

func TestEventPublishRules(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	e := evCreateEvent(t, base, owner.Token, org, nil)
	pub := base + evPath(org, e["id"].(string), "publish")
	expectErr(t, do(t, "POST", pub, owner.Token, nil), 409, "no_ticket_types")
	evCreateTT(t, base, owner.Token, org, e["id"].(string), nil)
	first := evPublish(t, base, owner.Token, org, e["id"].(string))
	if first["status"] != "published" {
		t.Fatalf("status %v", first["status"])
	}
	second := evPublish(t, base, owner.Token, org, e["id"].(string))
	if fmt.Sprint(first) != fmt.Sprint(second) {
		t.Fatalf("republish changed the event: %v -> %v", first, second)
	}
	// A published event can still be edited and get ticket types.
	if r := do(t, "PATCH", base+evPath(org, e["id"].(string)), owner.Token, map[string]any{"title": "Edited"}); r.Status != 200 {
		t.Fatalf("patch published: %d %s", r.Status, r.Body)
	}
	evCreateTT(t, base, owner.Token, org, e["id"].(string), map[string]any{"name": "Late"})
}

func TestCancelledEventRefusesChanges(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	e := evCreateEvent(t, base, owner.Token, org, nil)
	id := e["id"].(string)
	tt := evCreateTT(t, base, owner.Token, org, id, nil)
	evPublish(t, base, owner.Token, org, id)
	evSQL(t, fmt.Sprintf(`UPDATE events SET status = 'cancelled' WHERE id = '%s'`, id))

	expectErr(t, do(t, "PATCH", base+evPath(org, id), owner.Token, map[string]any{"title": "x"}), 409, "event_cancelled")
	expectErr(t, do(t, "POST", base+evPath(org, id, "publish"), owner.Token, nil), 409, "event_cancelled")
	expectErr(t, do(t, "POST", base+evPath(org, id, "ticket-types"), owner.Token,
		map[string]any{"name": "VIP", "price_cents": 1, "quantity": 1}), 409, "event_cancelled")
	expectErr(t, do(t, "PATCH", base+evPath(org, id, "ticket-types", tt["id"].(string)), owner.Token,
		map[string]any{"name": "x"}), 409, "event_cancelled")
	// 400 comes before 409.
	expectErr(t, do(t, "PATCH", base+evPath(org, id), owner.Token, map[string]any{"title": ""}), 400, "validation_error")
	expectErr(t, do(t, "POST", base+evPath(org, id, "ticket-types"), owner.Token, map[string]any{"name": "VIP"}), 400, "validation_error")
	// Members still see it; the public doesn't.
	m := do(t, "GET", base+evPath(org, id), owner.Token, nil).json(t)
	if m["event"].(map[string]any)["status"] != "cancelled" || m["event"].(map[string]any)["title"] != "Show" {
		t.Fatalf("member view: %v", m)
	}
	expectErr(t, do(t, "GET", base+"/api/events/"+id, "", nil), 404, "not_found")
	items, _ := evItems(t, base, "/api/events?org="+org.Slug, "")
	if len(items) != 0 {
		t.Fatalf("cancelled event listed: %v", items)
	}
}

func TestPublicEventRoutes(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	draft := evCreateEvent(t, base, owner.Token, org, map[string]any{"title": "Draft"})
	evCreateTT(t, base, owner.Token, org, draft["id"].(string), nil)
	expectErr(t, do(t, "GET", base+"/api/events/"+draft["id"].(string), "", nil), 404, "not_found")

	pub := evCreateEvent(t, base, owner.Token, org, map[string]any{"title": "Public"})
	tt := evCreateTT(t, base, owner.Token, org, pub["id"].(string), map[string]any{"quantity": 7})
	evPublish(t, base, owner.Token, org, pub["id"].(string))
	pub2 := evCreateEvent(t, base, owner.Token, org, map[string]any{"title": "Public 2"})
	evCreateTT(t, base, owner.Token, org, pub2["id"].(string), nil)
	evPublish(t, base, owner.Token, org, pub2["id"].(string))

	// Detail without a token.
	r := do(t, "GET", base+"/api/events/"+pub["id"].(string), "", nil)
	if r.Status != 200 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	m := r.json(t)
	if m["event"].(map[string]any)["id"] != pub["id"] || m["event"].(map[string]any)["status"] != "published" {
		t.Fatalf("public detail: %v", m)
	}
	tts := m["ticket_types"].([]any)
	if len(tts) != 1 || tts[0].(map[string]any)["id"] != tt["id"] || tts[0].(map[string]any)["remaining"] != float64(7) {
		t.Fatalf("public ticket types: %v", tts)
	}

	// List: published only, ?org= limits it, oldest first, each with its ticket types.
	items, next := evItems(t, base, "/api/events?org="+org.Slug, "")
	if got := evIDs(items); !slices.Equal(got, []string{pub["id"].(string), pub2["id"].(string)}) || next != nil {
		t.Fatalf("public list: %v %v", got, next)
	}
	if tts, ok := items[0]["ticket_types"].([]any); !ok || len(tts) != 1 || tts[0].(map[string]any)["id"] != tt["id"] {
		t.Fatalf("list item ticket types: %v", items[0]["ticket_types"])
	}
	page1, next := evItems(t, base, "/api/events?limit=1&org="+org.Slug, "")
	if len(page1) != 1 || next == nil {
		t.Fatalf("page 1: %v %v", page1, next)
	}
	page2, _ := evItems(t, base, "/api/events?limit=1&org="+org.Slug+"&cursor="+evQ(next.(string)), "")
	if got := evIDs(page2); !slices.Equal(got, []string{pub2["id"].(string)}) {
		t.Fatalf("page 2: %v", got)
	}
	if items, _ := evItems(t, base, "/api/events?org="+evSlug(), ""); len(items) != 0 {
		t.Fatalf("unknown slug: %v", items)
	}
	all, _ := evItems(t, base, "/api/events?limit=100", "")
	for _, e := range all {
		if e["status"] != "published" {
			t.Fatalf("unpublished event in public list: %v", e)
		}
	}
	expectErr(t, do(t, "GET", base+"/api/events?limit=0", "", nil), 400, "validation_error")
	expectErr(t, do(t, "GET", base+"/api/events?cursor=nope", "", nil), 400, "validation_error")
	expectErr(t, do(t, "GET", base+"/api/events/evt_nope", "", nil), 404, "not_found")
	expectErr(t, do(t, "GET", base+"/api/events/NOT-AN-ID", "", nil), 404, "not_found")
}

func TestEventAccess(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	e := evCreateEvent(t, base, owner.Token, org, nil)
	id := e["id"].(string)
	tt := evCreateTT(t, base, owner.Token, org, id, nil)
	ttPath := evPath(org, id, "ticket-types", tt["id"].(string))

	routes := []struct{ method, path string }{
		{"POST", evPath(org)}, {"GET", evPath(org)}, {"GET", evPath(org, id)}, {"PATCH", evPath(org, id)},
		{"POST", evPath(org, id, "publish")}, {"POST", evPath(org, id, "ticket-types")}, {"PATCH", ttPath},
	}
	// 401 without a valid token, even for an unknown org.
	for _, rt := range routes {
		expectErr(t, do(t, rt.method, base+rt.path, "", map[string]any{"title": "x"}), 401, "unauthenticated")
	}
	expectErr(t, do(t, "GET", base+"/api/orgs/org_nope/events", "bogus", nil), 401, "unauthenticated")

	// A stranger gets 404 everywhere, even with an invalid body (404 before 400).
	stranger := evNewUser(t, base)
	for _, rt := range routes {
		expectErr(t, do(t, rt.method, base+rt.path, stranger.Token, map[string]any{"bogus": 1}), 404, "not_found")
	}

	// An event of another org named under my org is 404; so is another event's ticket type.
	other, org2 := evSetup(t, base)
	e2 := evCreateEvent(t, base, other.Token, org2, nil)
	tt2 := evCreateTT(t, base, other.Token, org2, e2["id"].(string), nil)
	for _, rt := range []struct{ method, path string }{
		{"GET", evPath(org, e2["id"].(string))}, {"PATCH", evPath(org, e2["id"].(string))},
		{"POST", evPath(org, e2["id"].(string), "publish")}, {"POST", evPath(org, e2["id"].(string), "ticket-types")},
		{"PATCH", evPath(org, e2["id"].(string), "ticket-types", tt2["id"].(string))},
		{"PATCH", evPath(org, id, "ticket-types", tt2["id"].(string))},
	} {
		expectErr(t, do(t, rt.method, base+rt.path, owner.Token, map[string]any{"name": "hijack", "title": "hijack"}), 404, "not_found")
	}
	if got := do(t, "GET", base+evPath(org2, e2["id"].(string)), other.Token, nil).json(t)["event"].(map[string]any)["title"]; got != "Show" {
		t.Fatalf("other org's event changed: %v", got)
	}

	// Staff create, edit, publish and add ticket types.
	staff := evNewUser(t, base)
	evAddMember(t, base, owner, org, staff, "staff")
	se := evCreateEvent(t, base, staff.Token, org, nil)
	if r := do(t, "PATCH", base+evPath(org, se["id"].(string)), staff.Token, map[string]any{"title": "by staff"}); r.Status != 200 {
		t.Fatalf("staff patch: %d %s", r.Status, r.Body)
	}
	stt := evCreateTT(t, base, staff.Token, org, se["id"].(string), nil)
	if r := do(t, "PATCH", base+evPath(org, se["id"].(string), "ticket-types", stt["id"].(string)), staff.Token, map[string]any{"quantity": 20}); r.Status != 200 {
		t.Fatalf("staff tt patch: %d %s", r.Status, r.Body)
	}
	evPublish(t, base, staff.Token, org, se["id"].(string))
	if items, _ := evItems(t, base, evPath(org), staff.Token); len(items) != 2 {
		t.Fatalf("staff list: %d", len(items))
	}
}

func TestTicketTypeBoundsAndDefaults(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	e := evCreateEvent(t, base, owner.Token, org, nil)
	p := base + evPath(org, e["id"].(string), "ticket-types")

	r := do(t, "POST", p, owner.Token, map[string]any{"name": "GA", "price_cents": 0, "quantity": 1})
	if r.Status != 201 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	tt := r.json(t)["ticket_type"].(map[string]any)
	want := map[string]any{"name": "GA", "price_cents": float64(0), "quantity": float64(1), "max_per_order": float64(10),
		"remaining": float64(1), "sales_start": nil, "sales_end": nil, "event_id": e["id"]}
	for k, v := range want {
		if tt[k] != v {
			t.Errorf("%s = %v, want %v", k, tt[k], v)
		}
	}
	for _, k := range []string{"sold", "held", "org_id"} {
		if _, ok := tt[k]; ok {
			t.Errorf("internal field %s exposed", k)
		}
	}
	r = do(t, "POST", p, owner.Token, map[string]any{"name": "Max", "price_cents": 100_000_000, "quantity": 1_000_000,
		"max_per_order": 1000, "sales_start": "2027-01-01T10:00:00Z", "sales_end": "2027-01-02T10:00:00-05:00"})
	if r.Status != 201 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	tt = r.json(t)["ticket_type"].(map[string]any)
	if tt["sales_start"] != "2027-01-01T10:00:00.000Z" || tt["sales_end"] != "2027-01-02T15:00:00.000Z" {
		t.Fatalf("sales window %v %v", tt["sales_start"], tt["sales_end"])
	}

	for i, b := range []map[string]any{
		{"name": "x", "price_cents": -1, "quantity": 1}, {"name": "x", "price_cents": 100_000_001, "quantity": 1},
		{"name": "x", "price_cents": 1, "quantity": 0}, {"name": "x", "price_cents": 1, "quantity": 1_000_001},
		{"name": "x", "price_cents": 1, "quantity": 1, "max_per_order": 0},
		{"name": "x", "price_cents": 1, "quantity": 1, "max_per_order": 1001},
		{"name": "x", "price_cents": 1.5, "quantity": 1}, {"name": "x", "price_cents": "100", "quantity": 1},
		{"name": "x", "price_cents": 1e30, "quantity": 1},
		{"price_cents": 1, "quantity": 1}, {"name": "", "price_cents": 1, "quantity": 1}, {"name": "x", "quantity": 1},
		{"name": "x", "price_cents": 1}, {"name": "x", "price_cents": 1, "quantity": 1, "sales_start": "yesterday"},
		{"name": "x", "price_cents": 1, "quantity": 1, "sales_end": "2027-01-01T10:00"},
		{"name": "x", "price_cents": 1, "quantity": 1, "sales_start": "2027-01-02T00:00:00Z", "sales_end": "2027-01-01T00:00:00Z"},
		{"name": "x", "price_cents": 1, "quantity": 1, "remaining": 5},
	} {
		r := do(t, "POST", p, owner.Token, b)
		if r.Status != 400 || r.errCode(t) != "validation_error" {
			t.Errorf("case %d %v: %d %s", i, b, r.Status, r.Body)
		}
	}
}

func TestTicketTypePatch(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	e := evCreateEvent(t, base, owner.Token, org, nil)
	tt := evCreateTT(t, base, owner.Token, org, e["id"].(string), map[string]any{"quantity": 10,
		"sales_start": "2027-01-01T00:00:00Z", "sales_end": "2027-02-01T00:00:00Z"})
	p := base + evPath(org, e["id"].(string), "ticket-types", tt["id"].(string))

	r := do(t, "PATCH", p, owner.Token, map[string]any{"name": "Renamed"})
	if r.Status != 200 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	got := r.json(t)["ticket_type"].(map[string]any)
	for k, v := range tt {
		if k != "name" && got[k] != v {
			t.Errorf("%s changed: %v -> %v", k, v, got[k])
		}
	}
	got = do(t, "PATCH", p, owner.Token, map[string]any{"quantity": 4, "price_cents": 0, "sales_end": nil}).json(t)["ticket_type"].(map[string]any)
	if got["quantity"] != float64(4) || got["remaining"] != float64(4) || got["price_cents"] != float64(0) ||
		got["sales_end"] != nil || got["sales_start"] != "2027-01-01T00:00:00.000Z" || got["name"] != "Renamed" {
		t.Fatalf("patch: %v", got)
	}
	expectErr(t, do(t, "PATCH", p, owner.Token, map[string]any{"quantity": 0}), 400, "validation_error")
	expectErr(t, do(t, "PATCH", p, owner.Token, map[string]any{"quantity": nil}), 400, "validation_error")
	expectErr(t, do(t, "PATCH", p, owner.Token, map[string]any{"remaining": 100}), 400, "validation_error")
	expectErr(t, do(t, "PATCH", p, owner.Token, map[string]any{"event_id": "evt_x"}), 400, "validation_error")
	expectErr(t, do(t, "PATCH", p, owner.Token, map[string]any{"sales_end": "2026-01-01T00:00:00Z"}), 400, "validation_error")

	// remaining = quantity - sold - held, and quantity can't go below sold + held.
	evSQL(t, fmt.Sprintf(`UPDATE ticket_types SET sold = 2, held = 1 WHERE id = '%s'`, tt["id"]))
	got = do(t, "GET", base+evPath(org, e["id"].(string)), owner.Token, nil).json(t)["ticket_types"].([]any)[0].(map[string]any)
	if got["remaining"] != float64(1) {
		t.Fatalf("remaining %v", got["remaining"])
	}
	expectErr(t, do(t, "PATCH", p, owner.Token, map[string]any{"quantity": 2}), 409, "quantity_below_sold")
	got = do(t, "PATCH", p, owner.Token, map[string]any{"quantity": 3}).json(t)["ticket_type"].(map[string]any)
	if got["quantity"] != float64(3) || got["remaining"] != float64(0) {
		t.Fatalf("down to sold+held: %v", got)
	}
}

// Concurrent PATCHes of different fields must all stick (no lost update): 25 events and 25
// ticket types each get two PATCHes at the same moment, 100 requests in flight.
func TestConcurrentPatchesKeepEveryField(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	const n = 25
	evs := make([]string, n)
	tts := make([]string, n)
	for i := range n {
		evs[i] = evCreateEvent(t, base, owner.Token, org, nil)["id"].(string)
		tts[i] = evCreateTT(t, base, owner.Token, org, evs[i], nil)["id"].(string)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	fire := func(path string, body map[string]any) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if r := do(t, "PATCH", base+path, owner.Token, body); r.Status != 200 {
				t.Errorf("PATCH %s: %d %s", path, r.Status, r.Body)
			}
		}()
	}
	for i := range n {
		fire(evPath(org, evs[i]), map[string]any{"title": fmt.Sprintf("T%d", i)})
		fire(evPath(org, evs[i]), map[string]any{"description": fmt.Sprintf("D%d", i)})
		fire(evPath(org, evs[i], "ticket-types", tts[i]), map[string]any{"name": fmt.Sprintf("N%d", i)})
		fire(evPath(org, evs[i], "ticket-types", tts[i]), map[string]any{"price_cents": 100 + i})
	}
	close(start)
	wg.Wait()
	for i := range n {
		m := do(t, "GET", base+evPath(org, evs[i]), owner.Token, nil).json(t)
		e := m["event"].(map[string]any)
		tt := m["ticket_types"].([]any)[0].(map[string]any)
		if e["title"] != fmt.Sprintf("T%d", i) || e["description"] != fmt.Sprintf("D%d", i) {
			t.Errorf("event %d lost an update: %q %q", i, e["title"], e["description"])
		}
		if tt["name"] != fmt.Sprintf("N%d", i) || tt["price_cents"] != float64(100+i) {
			t.Errorf("ticket type %d lost an update: %v %v", i, tt["name"], tt["price_cents"])
		}
	}
}

// Publishing many times at once all answers 200 and leaves one published event.
func TestConcurrentPublish(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	id := evCreateEvent(t, base, owner.Token, org, nil)["id"].(string)
	evCreateTT(t, base, owner.Token, org, id, nil)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r := do(t, "POST", base+evPath(org, id, "publish"), owner.Token, nil)
			if r.Status != 200 || r.json(t)["event"].(map[string]any)["status"] != "published" {
				t.Errorf("publish: %d %s", r.Status, r.Body)
			}
		}()
	}
	close(start)
	wg.Wait()
	items, _ := evItems(t, base, "/api/events?org="+org.Slug, "")
	if len(items) != 1 || items[0]["id"] != id {
		t.Fatalf("public list: %v", items)
	}
}
