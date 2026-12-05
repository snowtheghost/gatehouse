package e2e

// Piece 7: "Waitlist" routes (join, leave, position). Promotion on cancel, expiry and
// refund needs those routes (pieces 4 to 6); until they land it is proven at the database
// level in internal/waitlist/waitlist_db_test.go.

import (
	"slices"
	"sync"
	"testing"
)

func wlPath(eventID, ttID, tail string) string {
	return "/api/events/" + eventID + "/ticket-types/" + ttID + "/waitlist" + tail
}

// wlEvent is a published event (starting at startsLocal, or the default future time when
// empty) with one ticket type of quantity 1, returned with the owner and org.
func wlEvent(t *testing.T, base, startsLocal string) (evUser, evOrg, string, string) {
	t.Helper()
	owner, org := evSetup(t, base)
	over := map[string]any{}
	if startsLocal != "" {
		over = map[string]any{"starts_at_local": startsLocal, "ends_at_local": "2020-01-01T23:00"}
	}
	e := evCreateEvent(t, base, owner.Token, org, over)
	id := e["id"].(string)
	tt := evCreateTT(t, base, owner.Token, org, id, map[string]any{"quantity": 1})
	evPublish(t, base, owner.Token, org, id)
	return owner, org, id, tt["id"].(string)
}

// wlSellOut makes the ticket type's remaining 0. Test-only setup through the database:
// the order routes (piece 4) are not merged yet.
func wlSellOut(t *testing.T, ttID string) {
	t.Helper()
	evSQL(t, `UPDATE ticket_types SET sold = quantity, held = 0 WHERE id = $1`, ttID)
}

func wlPosition(t *testing.T, r resp, status int) int {
	t.Helper()
	if r.Status != status {
		t.Fatalf("status %d, want %d: %s", r.Status, status, r.Body)
	}
	m := r.json(t)
	p, ok := m["position"].(float64)
	if !ok || len(m) != 1 {
		t.Fatalf("body %s, want {position}", r.Body)
	}
	return int(p)
}

// "POST .../waitlist  Authenticated  201 {position}", "DELETE .../waitlist  204",
// "GET .../waitlist/me  200 {position}, or 404 if not on the list".
// "Joining twice returns 409 already_on_waitlist." "Positions start at 1 and are first come,
// first served. When someone leaves ..., everyone behind them moves up. Leaving without
// being on the list returns 404."
func TestWaitlistJoinPositionLeave(t *testing.T) {
	base := baseURL(t)
	_, _, evt, tt := wlEvent(t, base, "")
	a, b, stranger := evNewUser(t, base), evNewUser(t, base), evNewUser(t, base)
	join, me := base+wlPath(evt, tt, ""), base+wlPath(evt, tt, "/me")

	// "a ticket type whose remaining is 0 (otherwise 409 not_sold_out)"
	expectErr(t, do(t, "POST", join, a.Token, nil), 409, "not_sold_out")
	wlSellOut(t, tt)

	if p := wlPosition(t, do(t, "POST", join, a.Token, nil), 201); p != 1 {
		t.Fatalf("a at %d", p)
	}
	if p := wlPosition(t, do(t, "POST", join, b.Token, nil), 201); p != 2 {
		t.Fatalf("b at %d", p)
	}
	expectErr(t, do(t, "POST", join, a.Token, nil), 409, "already_on_waitlist")
	if p := wlPosition(t, do(t, "GET", me, b.Token, nil), 200); p != 2 {
		t.Fatalf("b's /me %d", p)
	}
	expectErr(t, do(t, "GET", me, stranger.Token, nil), 404, "not_found")
	expectErr(t, do(t, "DELETE", join, stranger.Token, nil), 404, "not_found")

	if r := do(t, "DELETE", join, a.Token, nil); r.Status != 204 || len(r.Body) != 0 {
		t.Fatalf("leave: %d %q", r.Status, r.Body)
	}
	if p := wlPosition(t, do(t, "GET", me, b.Token, nil), 200); p != 1 {
		t.Fatalf("b did not move up: %d", p)
	}
	expectErr(t, do(t, "GET", me, a.Token, nil), 404, "not_found")
	expectErr(t, do(t, "DELETE", join, a.Token, nil), 404, "not_found")
	if p := wlPosition(t, do(t, "POST", join, a.Token, nil), 201); p != 2 {
		t.Fatalf("rejoin at %d, want the back of the line", p)
	}
}

// Authenticated routes: 401 first, then 404 for an event or ticket type the caller can't
// reach (unknown, draft, cancelled, or a ticket type of another event).
func TestWaitlistAuthAndNotFound(t *testing.T) {
	base := baseURL(t)
	owner, org, evt, tt := wlEvent(t, base, "")
	wlSellOut(t, tt)
	u := evNewUser(t, base)
	for _, m := range []struct{ method, tail string }{{"POST", ""}, {"DELETE", ""}, {"GET", "/me"}} {
		expectErr(t, do(t, m.method, base+wlPath(evt, tt, m.tail), "", nil), 401, "unauthenticated")
		expectErr(t, do(t, m.method, base+wlPath("evt_nope", tt, m.tail), "bogus", nil), 401, "unauthenticated")
	}

	draft := evCreateEvent(t, base, owner.Token, org, nil)["id"].(string)
	draftTT := evCreateTT(t, base, owner.Token, org, draft, map[string]any{"quantity": 1})["id"].(string)
	wlSellOut(t, draftTT)
	_, _, otherEvt, otherTT := wlEvent(t, base, "")
	wlSellOut(t, otherTT)
	for name, path := range map[string]string{
		"unknown event":                wlPath("evt_nope", tt, ""),
		"unknown ticket type":          wlPath(evt, "tt_nope", ""),
		"junk ids":                     wlPath("%27%20or%201=1", "TT-UPPER", ""),
		"draft event":                  wlPath(draft, draftTT, ""),
		"another event's ticket type":  wlPath(evt, otherTT, ""),
		"ticket type under that event": wlPath(otherEvt, tt, ""),
	} {
		r := do(t, "POST", base+path, u.Token, nil)
		if r.Status != 404 || r.errCode(t) != "not_found" {
			t.Errorf("%s: %d %s", name, r.Status, r.Body)
		}
	}

	// Cancelled (piece 8 not merged: set directly): 404 like any public route.
	evSQL(t, `UPDATE events SET status = 'cancelled' WHERE id = $1`, otherEvt)
	expectErr(t, do(t, "POST", base+wlPath(otherEvt, otherTT, ""), u.Token, nil), 404, "not_found")
}

// "Joining needs a published event that hasn't started (otherwise 404 or 409 sales_closed)".
func TestWaitlistStartedEventIsSalesClosed(t *testing.T) {
	base := baseURL(t)
	_, _, evt, tt := wlEvent(t, base, "2020-01-01T20:00")
	u := evNewUser(t, base)
	// Started beats not sold out: the event rule comes first.
	expectErr(t, do(t, "POST", base+wlPath(evt, tt, ""), u.Token, nil), 409, "sales_closed")
	wlSellOut(t, tt)
	expectErr(t, do(t, "POST", base+wlPath(evt, tt, ""), u.Token, nil), 409, "sales_closed")
}

// 30 users joining at once get distinct positions 1..30, first come first served, and each
// /me agrees with what POST answered.
func TestWaitlistConcurrentJoins(t *testing.T) {
	base := baseURL(t)
	_, _, evt, tt := wlEvent(t, base, "")
	wlSellOut(t, tt)
	const n = 30
	users := make([]evUser, n)
	for i := range users {
		users[i] = evNewUser(t, base)
	}
	got := make([]resp, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range users {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			got[i] = do(t, "POST", base+wlPath(evt, tt, ""), users[i].Token, nil)
		}()
	}
	close(start)
	wg.Wait()
	positions := make([]int, n)
	for i, r := range got {
		positions[i] = wlPosition(t, r, 201)
		if p := wlPosition(t, do(t, "GET", base+wlPath(evt, tt, "/me"), users[i].Token, nil), 200); p != positions[i] {
			t.Fatalf("user %d told %d, /me says %d", i, positions[i], p)
		}
	}
	slices.Sort(positions)
	for i, p := range positions {
		if p != i+1 {
			t.Fatalf("positions %v, want 1..%d", positions, n)
		}
	}
}
