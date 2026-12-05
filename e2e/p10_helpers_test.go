package e2e

// Helpers for piece 10 (CSV import and export). Every name starts with p10 so they never
// clash with other pieces' helpers in this package.
//
// Users, orgs, members, events and ticket types go through the API. What has no route on
// main yet (cancelling an event, held units, ticket statuses) is seeded with SQL, and
// some checks read the database (counters, ledger, orders). The psql command comes from GATEHOUSE_PSQL
// (split on spaces; it must read SQL on stdin), or `docker compose exec -T db psql` when
// docker is installed (CI). Without either, the tests that seed skip.

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// p10Base is baseURL for tests that also seed through SQL.
func p10Base(t *testing.T) string {
	t.Helper()
	p10PSQLCmd(t)
	return baseURL(t)
}

func p10PSQLCmd(t *testing.T) []string {
	t.Helper()
	if v := os.Getenv("GATEHOUSE_PSQL"); v != "" {
		return strings.Fields(v)
	}
	if _, err := exec.LookPath("docker"); err == nil {
		return []string{"docker", "compose", "-f", "../docker-compose.yml", "exec", "-T", "db",
			"psql", "-U", "gatehouse", "-d", "gatehouse"}
	}
	t.Skip("no GATEHOUSE_PSQL and no docker: cannot seed through SQL")
	return nil
}

// p10SQL runs sql with psql variables: vars are name, value pairs that sql reads as
// :'name', which psql quotes as a literal, so no value is spliced into the SQL text.
// Values must be plain ids or numbers (they also pass through the remote shell when
// GATEHOUSE_PSQL is an ssh command).
func p10SQL(t *testing.T, sql string, vars ...string) string {
	t.Helper()
	args := append(p10PSQLCmd(t), "-v", "ON_ERROR_STOP=1", "-qAt")
	for i := 0; i+1 < len(vars); i += 2 {
		if !p10PlainValue.MatchString(vars[i+1]) {
			t.Fatalf("psql variable %s=%q is not a plain id or number", vars[i], vars[i+1])
		}
		args = append(args, "-v", vars[i]+"="+vars[i+1])
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin = strings.NewReader(sql)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("psql: %v: %s", err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

var p10PlainValue = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

func p10Rand() string {
	b := make([]byte, 10)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// p10Do sends body as-is with contentType (the shared do always sends JSON).
func p10Do(t *testing.T, method, url, token, contentType string, body []byte) resp {
	t.Helper()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := httpc.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 500 {
		t.Errorf("%s %s: server error %d: %s", method, url, res.StatusCode, b)
	}
	return resp{res.StatusCode, res.Header, b}
}

// p10World is an owner, an org, an event and one ticket type named General.
type p10World struct {
	base, tok, orgID, eventID, ttID string
}

func p10NewWorld(t *testing.T, base string, quantity int) p10World {
	t.Helper()
	_, _, tok := newUser(t, base)
	org := createOrg(t, base, tok)
	w := p10World{base: base, tok: tok, orgID: org["id"].(string)}
	w.eventID = p10CreateEvent(t, w)
	w.ttID = p10CreateTicketType(t, w, w.eventID, "General", 2500, quantity)
	p10Publish(t, w, w.eventID)
	return w
}

func p10CreateEvent(t *testing.T, w p10World) string {
	t.Helper()
	r := do(t, "POST", w.base+"/api/orgs/"+w.orgID+"/events", w.tok, map[string]string{"title": "P10 Event",
		"description": "CSV", "timezone": "UTC", "starts_at_local": "2030-01-01T10:00", "ends_at_local": "2030-01-01T12:00"})
	if r.Status != 201 {
		t.Fatalf("create event: %d %s", r.Status, r.Body)
	}
	return r.json(t)["event"].(map[string]any)["id"].(string)
}

func p10CreateTicketType(t *testing.T, w p10World, eventID, name string, price, quantity int) string {
	t.Helper()
	r := do(t, "POST", w.base+"/api/orgs/"+w.orgID+"/events/"+eventID+"/ticket-types", w.tok,
		map[string]any{"name": name, "price_cents": price, "quantity": quantity})
	if r.Status != 201 {
		t.Fatalf("create ticket type: %d %s", r.Status, r.Body)
	}
	return r.json(t)["ticket_type"].(map[string]any)["id"].(string)
}

func p10Publish(t *testing.T, w p10World, eventID string) {
	t.Helper()
	if r := do(t, "POST", w.base+"/api/orgs/"+w.orgID+"/events/"+eventID+"/publish", w.tok, nil); r.Status != 200 {
		t.Fatalf("publish: %d %s", r.Status, r.Body)
	}
}

// p10AddTicketType adds a free ticket type to the world's event and returns its id.
func p10AddTicketType(t *testing.T, w p10World, name string, quantity int) string {
	t.Helper()
	return p10CreateTicketType(t, w, w.eventID, name, 0, quantity)
}

// p10AddEvent adds another event with one free ticket type named General to the world's
// org, in status draft, published or cancelled. Cancelling goes through SQL: the cancel
// route is piece 8's.
func p10AddEvent(t *testing.T, w p10World, status string) (string, string) {
	t.Helper()
	ev := p10CreateEvent(t, w)
	tt := p10CreateTicketType(t, w, ev, "General", 0, 100)
	switch status {
	case "published":
		p10Publish(t, w, ev)
	case "cancelled":
		p10SQL(t, `UPDATE events SET status = 'cancelled' WHERE id = :'ev';`, "ev", ev)
	}
	return ev, tt
}

// p10Member registers a user and adds it to the world's org with role; returns its token.
func p10Member(t *testing.T, w p10World, role string) string {
	t.Helper()
	_, email, tok := newUser(t, w.base)
	addMember(t, w.base, w.tok, w.orgID, email, role)
	return tok
}

func (w p10World) importURL() string {
	return w.base + "/api/orgs/" + w.orgID + "/events/" + w.eventID + "/attendees/import"
}

func (w p10World) exportURL() string {
	return w.base + "/api/orgs/" + w.orgID + "/events/" + w.eventID + "/attendees.csv"
}

// p10Multipart builds a multipart/form-data body with content in field.
func p10Multipart(t *testing.T, field string, content []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile(field, "attendees.csv")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(content)
	_ = mw.Close()
	return buf.Bytes(), mw.FormDataContentType()
}

func p10Upload(t *testing.T, url, token string, content []byte) resp {
	t.Helper()
	body, ct := p10Multipart(t, "file", content)
	return p10Do(t, "POST", url, token, ct, body)
}

type p10ImportResult struct {
	Imported int `json:"imported"`
	Errors   []struct {
		Row    int    `json:"row"`
		Reason string `json:"reason"`
	} `json:"errors"`
}

// p10Import uploads content as the owner and expects 200.
func p10Import(t *testing.T, w p10World, content string) p10ImportResult {
	t.Helper()
	r := p10Upload(t, w.importURL(), w.tok, []byte(content))
	if r.Status != 200 {
		t.Fatalf("import: %d %s", r.Status, r.Body)
	}
	var res p10ImportResult
	if err := json.Unmarshal(r.Body, &res); err != nil {
		t.Fatalf("import body: %v: %s", err, r.Body)
	}
	if res.Errors == nil {
		t.Fatalf("errors must be a list, never null: %s", r.Body)
	}
	return res
}

// p10Counts returns the event's ticket count and the world ticket type's sold and held counters.
func p10Counts(t *testing.T, w p10World) string {
	t.Helper()
	return p10SQL(t, `SELECT (SELECT count(*) FROM tickets WHERE event_id = :'ev') || ' ' || sold || ' ' || held
		FROM ticket_types WHERE id = :'tt';`, "ev", w.eventID, "tt", w.ttID)
}
