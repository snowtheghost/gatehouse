package e2e

// Piece 9: check-in and the attendee list.
//
// Spec: "A valid ticket for this event becomes checked_in with a checked_in_at timestamp.
// A second check-in returns 409 already_checked_in. If two scanners submit the same code at
// the same moment, exactly one gets 200. A void ticket returns 409 ticket_void. An unknown
// code, or a ticket for a different event, returns 404."
// "?q= matches a case-insensitive substring of the holder's name or email. % and _ are
// matched literally."

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

func TestCheckInMarksTicketOnce(t *testing.T) {
	base := baseURL(t)
	w := ckNewWorld(t, base)
	tk := ckTickets(t, w.org, w.event, w.tt, ckTicket{Name: "Ada"}, ckTicket{Name: "Bo"})

	before := time.Now().Add(-time.Minute)
	r := w.checkIn(t, w.owner, w.event, tk[0].Code)
	if r.Status != 200 {
		t.Fatalf("check-in: %d %s", r.Status, r.Body)
	}
	got := r.json(t)["ticket"].(map[string]any)
	if got["id"] != tk[0].ID || got["status"] != "checked_in" || got["holder_name"] != "Ada" || got["holder_email"] != tk[0].Email {
		t.Fatalf("ticket %v", got)
	}
	at, _ := got["checked_in_at"].(string)
	ts, err := time.Parse(time.RFC3339Nano, at)
	if !strings.HasSuffix(at, "Z") || err != nil || ts.Before(before) || ts.After(time.Now().Add(time.Minute)) {
		t.Fatalf("checked_in_at %q", at)
	}
	// Spec: Ticket is "id, order, ticket type, holder email, code, status"; check-in returns
	// 200 {ticket}. The caller just sent the code, so echoing it leaks nothing.
	if got["code"] != tk[0].Code {
		t.Fatalf("ticket.code %v, want the code sent %q", got["code"], tk[0].Code)
	}
	// the attendee list still never carries codes, checked-in or not
	items, _ := ckPage(t, do(t, "GET", w.url(w.event, "/attendees"), w.owner, nil))
	if len(items) != 2 {
		t.Fatalf("attendees: %v", items)
	}
	for _, it := range items {
		if _, has := it["code"]; has {
			t.Fatalf("attendee item carries the ticket code: %v", it)
		}
	}

	expectErr(t, w.checkIn(t, w.owner, w.event, tk[0].Code), 409, "already_checked_in")
	expectErr(t, w.checkIn(t, w.staff, w.event, tk[0].Code), 409, "already_checked_in")
	// the other ticket is untouched, and staff may check it in
	if st := ckStatus(t, tk[1].ID); st != "valid" {
		t.Fatalf("other ticket is %q", st)
	}
	if r := w.checkIn(t, w.staff, w.event, tk[1].Code); r.Status != 200 {
		t.Fatalf("staff check-in: %d %s", r.Status, r.Body)
	}
}

func TestCheckInVoidAndAlreadyCheckedInSeeds(t *testing.T) {
	base := baseURL(t)
	w := ckNewWorld(t, base)
	tk := ckTickets(t, w.org, w.event, w.tt, ckTicket{Status: "void"}, ckTicket{Status: "checked_in"})
	expectErr(t, w.checkIn(t, w.owner, w.event, tk[0].Code), 409, "ticket_void")
	expectErr(t, w.checkIn(t, w.owner, w.event, tk[1].Code), 409, "already_checked_in")
	if st := ckStatus(t, tk[0].ID); st != "void" {
		t.Fatalf("void ticket became %q", st)
	}
}

func TestCheckInUnknownCodeOrOtherEventIs404(t *testing.T) {
	base := baseURL(t)
	w := ckNewWorld(t, base)
	other, otherTT := w.addEvent(t)
	stranger := ckNewWorld(t, base)
	mine := ckTickets(t, w.org, w.event, w.tt)
	otherEv := ckTickets(t, w.org, other, otherTT)
	otherOrg := ckTickets(t, stranger.org, stranger.event, stranger.tt)

	expectErr(t, w.checkIn(t, w.owner, w.event, "no-such-code"), 404, "not_found")
	expectErr(t, w.checkIn(t, w.owner, w.event, strings.ToLower(mine[0].Code)), 404, "not_found")
	expectErr(t, w.checkIn(t, w.owner, w.event, otherEv[0].Code), 404, "not_found")
	expectErr(t, w.checkIn(t, w.owner, other, mine[0].Code), 404, "not_found")
	expectErr(t, w.checkIn(t, w.owner, w.event, otherOrg[0].Code), 404, "not_found")
	for _, id := range []string{mine[0].ID, otherEv[0].ID, otherOrg[0].ID} {
		if st := ckStatus(t, id); st != "valid" {
			t.Fatalf("ticket %s became %q", id, st)
		}
	}
	// the right event still works
	if r := w.checkIn(t, w.owner, other, otherEv[0].Code); r.Status != 200 {
		t.Fatalf("other event check-in: %d %s", r.Status, r.Body)
	}
}

func TestCheckInAccessAndValidationOrder(t *testing.T) {
	base := baseURL(t)
	w := ckNewWorld(t, base)
	stranger := ckNewWorld(t, base)
	tk := ckTickets(t, w.org, w.event, w.tt)
	_, attendee := register(t, base, uniqEmail())
	post := func(org, event, token string, body any) resp {
		return do(t, "POST", base+"/api/orgs/"+org+"/events/"+event+"/check-in", token, body)
	}
	good := map[string]string{"code": tk[0].Code}

	expectErr(t, post(w.org, w.event, "", good), 401, "unauthenticated")
	expectErr(t, post("org_nope", w.event, "bad-token", "{"), 401, "unauthenticated")
	expectErr(t, post(w.org, w.event, attendee, good), 404, "not_found")       // not a member
	expectErr(t, post(w.org, w.event, attendee, "{"), 404, "not_found")        // 404 before 400
	expectErr(t, post(w.org, w.event, stranger.owner, good), 404, "not_found") // owner of another org
	expectErr(t, post(w.org, "evt_nope", w.owner, good), 404, "not_found")
	expectErr(t, post(w.org, "evt_nope", w.owner, "{"), 404, "not_found")
	expectErr(t, post(w.org, stranger.event, w.owner, good), 404, "not_found") // another org's event under my org
	expectErr(t, post(stranger.org, stranger.event, w.owner, good), 404, "not_found")

	for _, body := range []any{"{", "", `{}`, `{"code":""}`, `{"code":null}`, `{"code":123}`, `{"code":["x"]}`,
		`{"code":"x","extra":1}`, `[]`} {
		expectErr(t, post(w.org, w.event, w.owner, body), 400, "validation_error")
	}
	if st := ckStatus(t, tk[0].ID); st != "valid" {
		t.Fatalf("ticket became %q", st)
	}
	if r := post(w.org, w.event, w.staff, good); r.Status != 200 {
		t.Fatalf("staff: %d %s", r.Status, r.Body)
	}
}

func TestCheckInConcurrentScansExactlyOneWins(t *testing.T) {
	base := baseURL(t)
	w := ckNewWorld(t, base)
	tk := ckTickets(t, w.org, w.event, w.tt)
	const n = 50
	statuses := make([]resp, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			tok := w.owner
			if i%2 == 1 {
				tok = w.staff
			}
			statuses[i] = w.checkIn(t, tok, w.event, tk[0].Code)
		}()
	}
	close(start)
	wg.Wait()
	ok := 0
	for _, r := range statuses {
		switch r.Status {
		case 200:
			ok++
		case 409:
			expectErr(t, r, 409, "already_checked_in")
		default:
			t.Fatalf("unexpected %d %s", r.Status, r.Body)
		}
	}
	if ok != 1 {
		t.Fatalf("%d scans got 200, want exactly 1", ok)
	}
}

func TestCheckInEmitsOneWebhookWithoutCode(t *testing.T) {
	base := baseURL(t)
	w := ckNewWorld(t, base)
	tk := ckTickets(t, w.org, w.event, w.tt, ckTicket{Name: "Hook"}, ckTicket{Status: "void"})
	ckQuery(t, `INSERT INTO webhooks (id, org_id, url, events, secret) VALUES
		($1, $3, 'https://example.com/a', '{ticket.checked_in}', 's'),
		($2, $3, 'https://example.com/b', '{order.paid}', 's')`, ids.New(ids.Webhook), ids.New(ids.Webhook), w.org)

	if r := w.checkIn(t, w.owner, w.event, tk[0].Code); r.Status != 200 {
		t.Fatalf("check-in: %d %s", r.Status, r.Body)
	}
	expectErr(t, w.checkIn(t, w.owner, w.event, tk[0].Code), 409, "already_checked_in")
	expectErr(t, w.checkIn(t, w.owner, w.event, tk[1].Code), 409, "ticket_void")

	out := ckQuery(t, `SELECT w.url, e.type, convert_from(e.payload, 'UTF8') FROM webhook_events e
		JOIN webhooks w ON w.id = e.webhook_id WHERE e.org_id = $1`, w.org)
	lines := strings.Split(out, "\n")
	if len(lines) != 1 {
		t.Fatalf("want exactly one outbox row, got %q", out)
	}
	parts := strings.SplitN(lines[0], "|", 3)
	if parts[0] != "https://example.com/a" || parts[1] != "ticket.checked_in" {
		t.Fatalf("outbox row %q", lines[0])
	}
	payload := parts[2]
	if !strings.Contains(payload, `"type":"ticket.checked_in"`) || !strings.Contains(payload, `"ticket":{`) ||
		!strings.Contains(payload, tk[0].ID) || !strings.Contains(payload, `"status":"checked_in"`) {
		t.Fatalf("payload %s", payload)
	}
	if strings.Contains(payload, tk[0].Code) || strings.Contains(payload, `"code"`) {
		t.Fatalf("ticket code in webhook payload: %s", payload)
	}
}

func TestAttendeesListAndSearch(t *testing.T) {
	base := baseURL(t)
	w := ckNewWorld(t, base)
	other, otherTT := w.addEvent(t)
	tk := ckTickets(t, w.org, w.event, w.tt,
		ckTicket{Name: "Ann 100%_real", Email: "ann-" + strings.ToLower(ids.TicketCode()[:8]) + "@example.com"},
		ckTicket{Name: "Bob Plain", Email: "Bob." + strings.ToUpper(ids.TicketCode()[:8]) + "@Example.com"},
		ckTicket{Name: "Bob Plain"},
		ckTicket{Name: "Cy Void", Status: "void"},
		ckTicket{Name: "Di In", Status: "checked_in"},
		ckTicket{Name: `Back\slash`},
	)
	ckTickets(t, w.org, other, otherTT, ckTicket{Name: "Ann Elsewhere"})

	list := func(q string) []map[string]any {
		u := w.url(w.event, "/attendees")
		if q != "" {
			u += "?q=" + url.QueryEscape(q)
		}
		items, next := ckPage(t, do(t, "GET", u, w.owner, nil))
		if next != nil {
			t.Fatalf("unexpected next_cursor")
		}
		return items
	}
	idsOf := func(items []map[string]any) []string {
		var out []string
		for _, it := range items {
			out = append(out, it["id"].(string))
		}
		return out
	}

	all := list("")
	if want := []string{tk[0].ID, tk[1].ID, tk[2].ID, tk[3].ID, tk[4].ID, tk[5].ID}; !slices.Equal(idsOf(all), want) {
		t.Fatalf("all (oldest first, every status, this event only): %v, want %v", idsOf(all), want)
	}
	for i, it := range all {
		if it["holder_email"] != tk[i].Email || it["holder_name"] != tk[i].Name || it["status"] != tk[i].Status {
			t.Fatalf("item %d: %v", i, it)
		}
		if _, has := it["code"]; has {
			t.Fatalf("attendee item carries the ticket code: %v", it)
		}
	}
	if all[4]["checked_in_at"] == nil || all[0]["checked_in_at"] != nil {
		t.Fatalf("checked_in_at: %v / %v", all[4]["checked_in_at"], all[0]["checked_in_at"])
	}

	for _, tc := range []struct {
		q    string
		want []string
	}{
		{"ANN", []string{tk[0].ID}},                              // name, case-insensitive
		{"bob plain", []string{tk[1].ID, tk[2].ID}},              // several
		{strings.ToLower(tk[1].Email[4:10]), []string{tk[1].ID}}, // email, case-insensitive
		{strings.ToUpper(tk[2].Email[2:12]), []string{tk[2].ID}}, // email substring
		{"%", []string{tk[0].ID}},                                // % literal
		{"_", []string{tk[0].ID}},                                // _ literal (no email has one)
		{"100%_r", []string{tk[0].ID}},
		{"0%r", nil},              // % is not a wildcard
		{"b_b", nil},              // _ is not a wildcard
		{`\`, []string{tk[5].ID}}, // backslash literal
		{`k\s`, []string{tk[5].ID}},
		{"zzzznope", nil},
		{"elsewhere", nil}, // other event
		{"void", []string{tk[3].ID}},
	} {
		if got := idsOf(list(tc.q)); !slices.Equal(got, tc.want) {
			t.Errorf("q=%q: got %v, want %v", tc.q, got, tc.want)
		}
	}
}

func TestAttendeesPagination(t *testing.T) {
	base := baseURL(t)
	w := ckNewWorld(t, base)
	var seed []ckTicket
	for i := range 5 {
		seed = append(seed, ckTicket{Name: fmt.Sprintf("Page %d", i)})
	}
	seed = append(seed, ckTicket{Name: "Other"})
	tk := ckTickets(t, w.org, w.event, w.tt, seed...)

	var got []string
	u := w.url(w.event, "/attendees?limit=2")
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("too many pages")
		}
		items, next := ckPage(t, do(t, "GET", u, w.staff, nil))
		if len(items) > 2 {
			t.Fatalf("page of %d", len(items))
		}
		for _, it := range items {
			got = append(got, it["id"].(string))
		}
		if next == nil {
			break
		}
		u = w.url(w.event, "/attendees?limit=2&cursor="+url.QueryEscape(*next))
	}
	var want []string
	for _, x := range tk {
		want = append(want, x.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("pages: %v, want %v", got, want)
	}

	// with ?q=, the cursor continues the filtered list
	items, next := ckPage(t, do(t, "GET", w.url(w.event, "/attendees?q=page&limit=3"), w.owner, nil))
	if len(items) != 3 || next == nil {
		t.Fatalf("q page 1: %d items", len(items))
	}
	items, next = ckPage(t, do(t, "GET", w.url(w.event, "/attendees?q=page&limit=3&cursor="+url.QueryEscape(*next)), w.owner, nil))
	if len(items) != 2 || next != nil || items[1]["id"] != tk[4].ID {
		t.Fatalf("q page 2: %v", items)
	}

	for _, q := range []string{"limit=0", "limit=-1", "limit=x", "cursor=nope", "cursor="} {
		expectErr(t, do(t, "GET", w.url(w.event, "/attendees?"+q), w.owner, nil), 400, "validation_error")
	}
	if items, _ := ckPage(t, do(t, "GET", w.url(w.event, "/attendees?limit=1000"), w.owner, nil)); len(items) != 6 {
		t.Fatalf("limit over 100: %d items", len(items))
	}
}

func TestAttendeesAccess(t *testing.T) {
	base := baseURL(t)
	w := ckNewWorld(t, base)
	stranger := ckNewWorld(t, base)
	ckTickets(t, stranger.org, stranger.event, stranger.tt, ckTicket{Name: "Secret"})
	_, attendee := register(t, base, uniqEmail())
	get := func(org, event, token string) resp {
		return do(t, "GET", base+"/api/orgs/"+org+"/events/"+event+"/attendees", token, nil)
	}
	expectErr(t, get(w.org, w.event, ""), 401, "unauthenticated")
	expectErr(t, get("org_nope", "evt_nope", "bad"), 401, "unauthenticated")
	expectErr(t, get(w.org, w.event, attendee), 404, "not_found")
	expectErr(t, get(stranger.org, stranger.event, w.owner), 404, "not_found")
	expectErr(t, get(w.org, stranger.event, w.owner), 404, "not_found")
	expectErr(t, get(w.org, "evt_nope", w.owner), 404, "not_found")
	expectErr(t, do(t, "GET", w.url("evt_nope", "/attendees?limit=0"), w.owner, nil), 404, "not_found") // 404 before 400
	expectErr(t, do(t, "GET", base+"/api/orgs/"+w.org+"/events/"+w.event+"/attendees?limit=0", attendee, nil), 404, "not_found")
	for _, tok := range []string{w.owner, w.staff} {
		if items, _ := ckPage(t, get(w.org, w.event, tok)); len(items) != 0 {
			t.Fatalf("empty event lists %v", items)
		}
	}
}

// Spec: "p95 latency stays under 500 ms ... the attendee list ... List routes are called
// with their default limit." 10,000 tickets on one event, 50 concurrent clients.
func TestAttendeesP95UnderLoad(t *testing.T) {
	base := baseURL(t)
	w := ckNewWorld(t, base)
	ckQuery(t, `INSERT INTO tickets (id, code, org_id, event_id, ticket_type_id, holder_email, holder_name, price_cents)
		SELECT 'tkt_p9load' || md5(random()::text) || g, upper(md5(random()::text)) || g, $1, $2, $3,
			'load' || g || '@example.com', 'Load ' || g, 0
		FROM generate_series(1, 10000) g`, w.org, w.event, w.tt)

	if items, next := ckPage(t, do(t, "GET", w.url(w.event, "/attendees"), w.owner, nil)); len(items) != 50 || next == nil {
		t.Fatalf("default page: %d items", len(items))
	}
	_, next := ckPage(t, do(t, "GET", w.url(w.event, "/attendees?limit=100"), w.owner, nil))
	paths := []string{"/attendees", "/attendees?q=load%201", "/attendees?q=9999", "/attendees?cursor=" + url.QueryEscape(*next)}

	const clients, perClient = 50, 6
	var mu sync.Mutex
	var durs []time.Duration
	var wg sync.WaitGroup
	for c := range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range perClient {
				start := time.Now()
				r := do(t, "GET", w.url(w.event, paths[(c+i)%len(paths)]), w.owner, nil)
				d := time.Since(start)
				if r.Status != 200 {
					t.Errorf("status %d: %s", r.Status, r.Body)
					return
				}
				mu.Lock()
				durs = append(durs, d)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(durs) != clients*perClient {
		t.Fatalf("%d of %d requests succeeded", len(durs), clients*perClient)
	}
	slices.Sort(durs)
	p95 := durs[len(durs)*95/100]
	t.Logf("attendee list: %d requests, p50 %v, p95 %v, max %v", len(durs), durs[len(durs)/2], p95, durs[len(durs)-1])
	if p95 > 500*time.Millisecond {
		t.Fatalf("p95 %v over 500 ms", p95)
	}
}
