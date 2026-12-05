package e2e

// Test-only helpers for piece 9 (check-in, attendee list). Names carry a ck prefix so they
// never collide with other pieces' helpers in this package.
//
// Orgs, events, ticket types and tickets are seeded with SQL straight into the app's
// database (the routes that create them are built by other pieces). GATEHOUSE_PSQL is a
// shell command that runs psql against that database; the default fits CI, where the app
// runs under `docker compose` on the same host. Example for a remote Docker host:
//
//	GATEHOUSE_PSQL='ssh host docker exec -i jr-p9-db-1 psql -U gatehouse -d gatehouse'

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/snowtheghost/gatehouse/internal/platform/ids"
)

var ckHTTP = &http.Client{
	Timeout:       30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// ckSQLSlots bounds concurrent psql runs (each may be an ssh connection).
var ckSQLSlots = make(chan struct{}, 4)

func ckBase(t *testing.T) string {
	t.Helper()
	u := strings.TrimRight(os.Getenv("GATEHOUSE_URL"), "/")
	if u == "" {
		t.Skip("GATEHOUSE_URL not set")
	}
	t.Parallel()
	return u
}

type ckResp struct {
	Status int
	Body   []byte
}

func (r ckResp) obj(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Body, &m); err != nil {
		t.Fatalf("status %d, body is not a JSON object: %q", r.Status, r.Body)
	}
	return m
}

// items returns the items of a list response, checking the page shape.
func (r ckResp) items(t *testing.T) ([]map[string]any, *string) {
	t.Helper()
	if r.Status != 200 {
		t.Fatalf("list: status %d: %s", r.Status, r.Body)
	}
	var p struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	if err := json.Unmarshal(r.Body, &p); err != nil || p.Items == nil {
		t.Fatalf("not a page: %s", r.Body)
	}
	return p.Items, p.NextCursor
}

func ckDo(t *testing.T, method, url, token string, body any) ckResp {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		j, _ := json.Marshal(b)
		rd = bytes.NewReader(j)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := ckHTTP.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 500 {
		t.Errorf("%s %s: server error %d: %s", method, url, res.StatusCode, b)
	}
	return ckResp{res.StatusCode, b}
}

func ckExpect(t *testing.T, r ckResp, status int, code string) {
	t.Helper()
	if r.Status != status {
		t.Fatalf("status %d, want %d: %s", r.Status, status, r.Body)
	}
	e, _ := r.obj(t)["error"].(map[string]any)
	if e == nil || e["code"] != code {
		t.Fatalf("error %v, want code %q", e, code)
	}
	if _, ok := e["message"].(string); !ok {
		t.Fatalf("error without message: %s", r.Body)
	}
}

// ckRegister registers a fresh user through the API and returns its id and token.
func ckRegister(t *testing.T, base, name string) (id, email, token string) {
	t.Helper()
	email = "p9-" + strings.ToLower(ids.TicketCode()[:16]) + "@example.com"
	r := ckDo(t, "POST", base+"/api/auth/register", "", map[string]string{"email": email, "password": "correct horse battery", "name": name})
	if r.Status != 201 {
		t.Fatalf("register: %d %s", r.Status, r.Body)
	}
	m := r.obj(t)
	return m["user"].(map[string]any)["id"].(string), email, m["token"].(string)
}

// ckSQL runs sql (several statements allowed) and returns psql's unaligned, tuples-only output.
func ckSQL(t *testing.T, sql string) string {
	t.Helper()
	psql := os.Getenv("GATEHOUSE_PSQL")
	if psql == "" {
		psql = "docker compose exec -T db psql -U gatehouse -d gatehouse"
	}
	ckSQLSlots <- struct{}{}
	defer func() { <-ckSQLSlots }()
	cmd := exec.Command("sh", "-c", psql+" -X -q -t -A -v ON_ERROR_STOP=1")
	cmd.Stdin = strings.NewReader(sql)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("seed SQL failed (set GATEHOUSE_PSQL?): %v: %s", err, errb.String())
	}
	return strings.TrimSpace(out.String())
}

// lit quotes s as an SQL string literal.
func lit(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// ckWorld is an org with an owner and a staff member, one published event and one ticket type.
type ckWorld struct {
	base, org, event, tt string
	owner, staff         string // tokens
}

func ckNewWorld(t *testing.T, base string) ckWorld {
	t.Helper()
	ownerID, _, owner := ckRegister(t, base, "Owner")
	staffID, _, staff := ckRegister(t, base, "Staff")
	w := ckWorld{base: base, org: ids.New(ids.Org), owner: owner, staff: staff}
	sql := fmt.Sprintf(`INSERT INTO orgs (id, name, slug) VALUES (%[1]s, 'P9 org', replace(%[1]s, '_', '-'));
INSERT INTO memberships (org_id, user_id, role) VALUES (%[1]s, %[2]s, 'owner'), (%[1]s, %[3]s, 'staff');
`, lit(w.org), lit(ownerID), lit(staffID))
	var seed string
	w.event, w.tt, seed = ckEventSQL(w.org)
	ckSQL(t, sql+seed)
	return w
}

// ckEventSQL returns the ids and the SQL for a published event with one ticket type in org.
func ckEventSQL(org string) (event, tt, sql string) {
	event, tt = ids.New(ids.Event), ids.New(ids.TicketTyp)
	sql = fmt.Sprintf(`INSERT INTO events (id, org_id, title, timezone, starts_at, ends_at, starts_at_local, ends_at_local, status)
VALUES (%[1]s, %[2]s, 'P9 event', 'UTC', now() + interval '30 days', now() + interval '31 days', '2027-01-01T10:00', '2027-01-02T10:00', 'published');
INSERT INTO ticket_types (id, event_id, name, price_cents, quantity) VALUES (%[3]s, %[1]s, 'General', 0, 1000000);
`, lit(event), lit(org), lit(tt))
	return event, tt, sql
}

// ckAddEvent adds another published event with a ticket type to org.
func ckAddEvent(t *testing.T, org string) (event, tt string) {
	t.Helper()
	event, tt, sql := ckEventSQL(org)
	ckSQL(t, sql)
	return event, tt
}

type ckTicket struct {
	ID, Code, Email, Name, Status string
}

// ckTickets inserts complimentary tickets (no order) for event, in the given order (oldest first).
// Empty fields get defaults: a fresh id, code and email, status valid. No tickets given: one default.
func ckTickets(t *testing.T, org, event, tt string, ts ...ckTicket) []ckTicket {
	t.Helper()
	if len(ts) == 0 {
		ts = []ckTicket{{}}
	}
	var sb strings.Builder
	for i := range ts {
		tk := &ts[i]
		if tk.ID == "" {
			tk.ID = ids.New(ids.Ticket)
		}
		if tk.Code == "" {
			tk.Code = ids.TicketCode()
		}
		if tk.Status == "" {
			tk.Status = "valid"
		}
		if tk.Email == "" {
			tk.Email = "holder-" + strings.ToLower(ids.TicketCode()[:12]) + "@example.com"
		}
		checked, voided := "NULL", "NULL"
		if tk.Status == "checked_in" {
			checked = "now()"
		}
		if tk.Status == "void" {
			voided = "now()"
		}
		fmt.Fprintf(&sb, `INSERT INTO tickets (id, code, org_id, event_id, ticket_type_id, holder_email, holder_name, status, price_cents, checked_in_at, voided_at)
VALUES (%s, %s, %s, %s, %s, %s, %s, %s, 0, %s, %s);
`, lit(tk.ID), lit(tk.Code), lit(org), lit(event), lit(tt), lit(tk.Email), lit(tk.Name), lit(tk.Status), checked, voided)
	}
	ckSQL(t, sb.String())
	return ts
}

func (w ckWorld) url(event, tail string) string {
	return w.base + "/api/orgs/" + w.org + "/events/" + event + tail
}

func (w ckWorld) checkIn(t *testing.T, token, event, code string) ckResp {
	t.Helper()
	return ckDo(t, "POST", w.url(event, "/check-in"), token, map[string]string{"code": code})
}
