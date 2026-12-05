package e2e

// Addendum B, section 1 (piece B2): the three promo code routes. Order use is in
// b2_promo_orders_test.go.

import (
	"strings"
	"testing"
)

// "POST /api/orgs/{orgId}/events/{eventId}/promo-codes | Owner, staff | 201 {promo_code}";
// "returned in upper case"; "Responses also include id, redemptions ... and created_at";
// "active Defaults to true"; "Omitted or empty means every ticket type of the event".
func TestPromoCreateAndList(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	code := prCode()
	p := prMust(t, w, map[string]any{"code": code, "discount_type": "amount", "discount_value": 500})
	if p["code"] != strings.ToUpper(code) {
		t.Fatalf("code %v, want %s", p["code"], strings.ToUpper(code))
	}
	if id, _ := p["id"].(string); id == "" {
		t.Fatalf("no id: %v", p)
	}
	for k, want := range map[string]any{"discount_type": "amount", "discount_value": 500.0, "active": true,
		"redemptions": 0.0, "max_redemptions": nil, "starts_at": nil, "ends_at": nil} {
		if got, ok := p[k]; !ok || got != want {
			t.Fatalf("%s = %v (present %v), want %v: %v", k, got, ok, want, p)
		}
	}
	if ids, ok := p["ticket_type_ids"].([]any); !ok || len(ids) != 0 {
		t.Fatalf("ticket_type_ids %v, want []", p["ticket_type_ids"])
	}
	if c, _ := p["created_at"].(string); !strings.HasSuffix(c, "Z") {
		t.Fatalf("created_at %v", p["created_at"])
	}

	// every field, as staff
	staffID, staffEmail, staff := newUser(t, base)
	_ = staffID
	addMember(t, base, w.owner, w.orgID, staffEmail, "staff")
	r := prCreate(t, w, staff, map[string]any{"code": "Full-" + prCode()[3:], "discount_type": "percent", "discount_value": 100,
		"max_redemptions": 3, "ticket_type_ids": []string{w.ttID}, "starts_at": "2026-01-01T00:00:00Z",
		"ends_at": "2030-01-01T00:00:00Z", "active": false})
	if r.Status != 201 {
		t.Fatalf("staff create: %d %s", r.Status, r.Body)
	}
	q := r.json(t)["promo_code"].(map[string]any)
	if q["max_redemptions"] != 3.0 || q["active"] != false || q["starts_at"] != "2026-01-01T00:00:00.000Z" ||
		q["ends_at"] != "2030-01-01T00:00:00.000Z" || len(q["ticket_type_ids"].([]any)) != 1 || q["ticket_type_ids"].([]any)[0] != w.ttID {
		t.Fatalf("fields not as sent: %v", q)
	}

	// paginated list, oldest first
	items, _ := evItems(t, base, prPath(w)+"?limit=1", w.owner)
	if len(items) != 1 || items[0]["id"] != p["id"] {
		t.Fatalf("first page %v", items)
	}
	all := prList(t, w)
	if len(all) != 2 || all[0]["id"] != p["id"] || all[1]["id"] != q["id"] {
		t.Fatalf("list %v", all)
	}
	if _, ok := all[0]["redemptions"]; !ok {
		t.Fatalf("list item without redemptions: %v", all[0])
	}
}

// Every field rule on create is 400 validation_error.
func TestPromoCreateValidation(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	other := ordNewWorld(t, base, nil)                                                              // another org's event and ticket type
	ownTT2 := ordNewTT(t, base, w.owner, w.orgID, ordNewEvent(t, base, w.owner, w.orgID, nil), nil) // same org, other event
	cases := map[string]any{
		"code missing":            prBody(map[string]any{"code": nil}),
		"code null":               map[string]any{"code": nil, "discount_type": "percent", "discount_value": 10},
		"code 3 chars":            prBody(map[string]any{"code": "abc"}),
		"code 33 chars":           prBody(map[string]any{"code": strings.Repeat("a", 33)}),
		"code space":              prBody(map[string]any{"code": "SAVE 10"}),
		"code underscore":         prBody(map[string]any{"code": "SAVE_10"}),
		"code accented":           prBody(map[string]any{"code": "SAVÉ10"}),
		"code number":             prBody(map[string]any{"code": 12345}),
		"type missing":            prBody(map[string]any{"discount_type": nil}),
		"type bad":                prBody(map[string]any{"discount_type": "fixed"}),
		"type upper":              prBody(map[string]any{"discount_type": "PERCENT"}),
		"value missing":           prBody(map[string]any{"discount_value": nil}),
		"percent 0":               prBody(map[string]any{"discount_value": 0}),
		"percent 101":             prBody(map[string]any{"discount_value": 101}),
		"percent negative":        prBody(map[string]any{"discount_value": -5}),
		"amount 0":                prBody(map[string]any{"discount_type": "amount", "discount_value": 0}),
		"value fraction":          prBody(map[string]any{"discount_value": 10.5}),
		"value string":            prBody(map[string]any{"discount_value": "10"}),
		"max 0":                   prBody(map[string]any{"max_redemptions": 0}),
		"max negative":            prBody(map[string]any{"max_redemptions": -1}),
		"max fraction":            prBody(map[string]any{"max_redemptions": 1.5}),
		"tt other org":            prBody(map[string]any{"ticket_type_ids": []string{other.ttID}}),
		"tt other event same org": prBody(map[string]any{"ticket_type_ids": []string{ownTT2}}),
		"tt unknown":              prBody(map[string]any{"ticket_type_ids": []string{"tt_nope"}}),
		"tt mixed":                prBody(map[string]any{"ticket_type_ids": []string{w.ttID, other.ttID}}),
		"tt not a list":           prBody(map[string]any{"ticket_type_ids": w.ttID}),
		"starts bad":              prBody(map[string]any{"starts_at": "tomorrow"}),
		"ends bad":                prBody(map[string]any{"ends_at": "2030-01-01"}),
		"ends before starts":      prBody(map[string]any{"starts_at": "2030-01-02T00:00:00Z", "ends_at": "2030-01-01T00:00:00Z"}),
		"ends equals starts":      prBody(map[string]any{"starts_at": "2030-01-01T00:00:00Z", "ends_at": "2030-01-01T00:00:00Z"}),
		"active string":           prBody(map[string]any{"active": "yes"}),
		"unknown field":           prBody(map[string]any{"redemptions": 5}),
		"not an object":           []any{1},
	}
	for name, body := range cases {
		expectErr(t, prCreate(t, w, w.owner, body), 400, "validation_error")
		_ = name
	}
	if n := len(prList(t, w)); n != 0 {
		t.Fatalf("%d promo codes created by bad bodies", n)
	}
	// boundaries that are fine
	for _, over := range []map[string]any{
		{"code": "abcd"}, {"code": strings.Repeat("Z", 32)}, {"code": "a-b-c-1"},
		{"discount_value": 1}, {"discount_value": 100},
		{"discount_type": "amount", "discount_value": 1}, {"discount_type": "amount", "discount_value": 1_000_000_000},
		{"max_redemptions": 1}, {"max_redemptions": nil}, {"ticket_type_ids": []string{}}, {"active": true},
		{"starts_at": "2030-01-01T00:00:00+02:00"}, {"ends_at": "2020-01-01T00:00:00Z"},
	} {
		prMust(t, w, over)
	}
}

// "Unique within the event, otherwise 409 promo_code_taken"; "Matched without regard to
// case". Another event may use the same code. Twenty creates of one code at once: exactly
// one wins (the unique index, never a check-then-insert race).
func TestPromoCodeTaken(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	code := prCode()
	prMust(t, w, map[string]any{"code": code})
	expectErr(t, prCreate(t, w, w.owner, prBody(map[string]any{"code": strings.ToUpper(code)})), 409, "promo_code_taken")
	expectErr(t, prCreate(t, w, w.owner, prBody(map[string]any{"code": code, "discount_type": "amount"})), 409, "promo_code_taken")
	// 400 comes before 409
	expectErr(t, prCreate(t, w, w.owner, prBody(map[string]any{"code": code, "discount_value": 0})), 400, "validation_error")

	w2 := w
	w2.eventID = ordNewEvent(t, base, w.owner, w.orgID, nil)
	prMust(t, w2, map[string]any{"code": code})

	race := prCode()
	rs, errs := ordParallel(20, func(i int) (resp, error) {
		c := race
		if i%2 == 1 {
			c = strings.ToUpper(race)
		}
		return ordSend("POST", base+prPath(w), w.owner, "", prBody(map[string]any{"code": c}))
	})
	won := 0
	for i, r := range rs {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		switch r.Status {
		case 201:
			won++
		case 409:
			if r.errCode(t) != "promo_code_taken" {
				t.Fatalf("race loser: %s", r.Body)
			}
		default:
			t.Fatalf("race: %d %s", r.Status, r.Body)
		}
	}
	if won != 1 {
		t.Fatalf("%d creates of one code won, want 1", won)
	}
}

// "Only max_redemptions, ends_at and active can change. Any other field returns 400."
// "Lowering max_redemptions below the current redemptions returns 409
// max_redemptions_below_used." "Promo codes can't be deleted."
func TestPromoPatch(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, map[string]any{"quantity": 20})
	p := prMust(t, w, map[string]any{"starts_at": "2026-01-01T00:00:00Z", "max_redemptions": 5})
	id := p["id"].(string)

	r := prPatch(t, w, w.owner, id, map[string]any{"max_redemptions": 7, "ends_at": "2031-05-05T10:00:00Z", "active": false})
	if r.Status != 200 {
		t.Fatalf("patch: %d %s", r.Status, r.Body)
	}
	q := r.json(t)["promo_code"].(map[string]any)
	if q["max_redemptions"] != 7.0 || q["ends_at"] != "2031-05-05T10:00:00.000Z" || q["active"] != false ||
		q["code"] != p["code"] || q["discount_value"] != p["discount_value"] || q["id"] != id {
		t.Fatalf("patched %v", q)
	}
	// null max is unlimited, null ends_at clears it, {} changes nothing
	r = prPatch(t, w, w.owner, id, map[string]any{"max_redemptions": nil, "ends_at": nil, "active": true})
	q = r.json(t)["promo_code"].(map[string]any)
	if r.Status != 200 || q["max_redemptions"] != nil || q["ends_at"] != nil || q["active"] != true {
		t.Fatalf("patch nulls: %d %s", r.Status, r.Body)
	}
	if r = prPatch(t, w, w.owner, id, map[string]any{}); r.Status != 200 {
		t.Fatalf("empty patch: %d %s", r.Status, r.Body)
	}

	for _, body := range []any{
		map[string]any{"code": "OTHER1"}, map[string]any{"discount_type": "amount"}, map[string]any{"discount_value": 20},
		map[string]any{"ticket_type_ids": []string{}}, map[string]any{"starts_at": "2026-02-01T00:00:00Z"},
		map[string]any{"redemptions": 0}, map[string]any{"id": id}, map[string]any{"created_at": "2026-01-01T00:00:00Z"},
		map[string]any{"active": true, "code": "OTHER1"},
		map[string]any{"max_redemptions": 0}, map[string]any{"max_redemptions": "3"}, map[string]any{"active": nil},
		map[string]any{"active": "no"}, map[string]any{"ends_at": "soon"},
		map[string]any{"ends_at": "2025-12-31T00:00:00Z"}, // before starts_at
		map[string]any{"ends_at": "2026-01-01T00:00:00Z"}, // equal to starts_at
	} {
		expectErr(t, prPatch(t, w, w.owner, id, body), 400, "validation_error")
	}

	// redemptions: three users, then max 2 is below used, max 3 is fine
	for i := 0; i < 3; i++ {
		_, _, buyer := newUser(t, base)
		prOrderOK(t, w, buyer, p["code"])
	}
	expectErr(t, prPatch(t, w, w.owner, id, map[string]any{"max_redemptions": 2}), 409, "max_redemptions_below_used")
	// 400 before 409
	expectErr(t, prPatch(t, w, w.owner, id, map[string]any{"max_redemptions": 2, "code": "X"}), 400, "validation_error")
	if r = prPatch(t, w, w.owner, id, map[string]any{"max_redemptions": 3}); r.Status != 200 {
		t.Fatalf("max to used: %d %s", r.Status, r.Body)
	}

	// no delete route: the code is still there afterwards
	r = do(t, "DELETE", base+prPath(w, id), w.owner, nil)
	if r.Status < 400 {
		t.Fatalf("DELETE answered %d", r.Status)
	}
	if n := len(prList(t, w)); n != 1 {
		t.Fatalf("%d codes after DELETE", n)
	}
}

// D26: creating or editing a promo code on a cancelled event is 409 event_cancelled; the
// list still works.
func TestPromoCancelledEvent(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	p := prMust(t, w, nil)
	cxCancelOK(t, w)
	expectErr(t, prCreate(t, w, w.owner, prBody(nil)), 409, "event_cancelled")
	expectErr(t, prPatch(t, w, w.owner, p["id"].(string), map[string]any{"active": false}), 409, "event_cancelled")
	// 400 before 409
	expectErr(t, prCreate(t, w, w.owner, prBody(map[string]any{"code": "x"})), 400, "validation_error")
	expectErr(t, prPatch(t, w, w.owner, p["id"].(string), map[string]any{"code": "x"}), 400, "validation_error")
	if n := len(prList(t, w)); n != 1 {
		t.Fatalf("list after cancel: %d", n)
	}
}

// Who: owner and staff of the event's org; staff in teams only for events they cover
// (Addendum A, T36); everyone else 404; no token 401. A promo code of another event is 404.
func TestPromoAccess(t *testing.T) {
	base := baseURL(t)
	owner, org := evSetup(t, base)
	teamA := tmTeam(t, base, owner.Token, org, "A", "")
	teamB := tmTeam(t, base, owner.Token, org, "B", "")
	staffA := tmStaff(t, base, owner, org)
	tmMustJoin(t, base, owner.Token, org, teamA, staffA.ID, "member")
	evB := evCreateEvent(t, base, owner.Token, org, map[string]any{"team_id": teamB})["id"].(string)
	ttB := evCreateTT(t, base, owner.Token, org, evB, nil)["id"].(string)
	wB := ordWorld{base: base, ownerID: owner.ID, owner: owner.Token, orgID: org.ID, eventID: evB, ttID: ttB}
	pB := prMust(t, wB, nil)
	evA := evCreateEvent(t, base, owner.Token, org, map[string]any{"team_id": teamA})["id"].(string)
	wA := wB
	wA.eventID = evA

	// staff in team A: event B is hidden (404 on all three routes), event A works
	expectErr(t, prCreate(t, wB, staffA.Token, prBody(nil)), 404, "not_found")
	expectErr(t, do(t, "GET", base+prPath(wB), staffA.Token, nil), 404, "not_found")
	expectErr(t, prPatch(t, wB, staffA.Token, pB["id"].(string), map[string]any{"active": false}), 404, "not_found")
	expectErr(t, prCreate(t, wB, staffA.Token, "not json"), 404, "not_found") // 404 before 400
	if r := prCreate(t, wA, staffA.Token, prBody(nil)); r.Status != 201 {
		t.Fatalf("staff on covered event: %d %s", r.Status, r.Body)
	}

	// strangers: 404; no token: 401
	stranger := evNewUser(t, base)
	expectErr(t, prCreate(t, wB, stranger.Token, prBody(nil)), 404, "not_found")
	expectErr(t, do(t, "GET", base+prPath(wB), stranger.Token, nil), 404, "not_found")
	expectErr(t, prPatch(t, wB, stranger.Token, pB["id"].(string), map[string]any{"active": false}), 404, "not_found")
	expectErr(t, prCreate(t, wB, "", prBody(nil)), 401, "unauthenticated")
	expectErr(t, do(t, "GET", base+prPath(wB), "", nil), 401, "unauthenticated")
	expectErr(t, prPatch(t, wB, "", pB["id"].(string), map[string]any{}), 401, "unauthenticated")

	// another org's owner with its own event cannot reach this one through their org id
	other := ordNewWorld(t, base, nil)
	cross := other
	cross.eventID = evB
	expectErr(t, prCreate(t, cross, other.owner, prBody(nil)), 404, "not_found")
	expectErr(t, prPatch(t, cross, other.owner, pB["id"].(string), map[string]any{"active": false}), 404, "not_found")

	// a promo code through another event's path, an unknown id: 404
	expectErr(t, prPatch(t, wA, owner.Token, pB["id"].(string), map[string]any{"active": false}), 404, "not_found")
	expectErr(t, prPatch(t, wB, owner.Token, "promo_nope", map[string]any{"active": false}), 404, "not_found")
	expectErr(t, prPatch(t, wB, owner.Token, "PRM_UPPER", map[string]any{"active": false}), 404, "not_found")
	if got := prList(t, wB)[0]; got["active"] != true {
		t.Fatalf("a refused PATCH changed the code: %v", got)
	}
}
