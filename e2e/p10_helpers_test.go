package e2e

// Helpers for piece 10 (CSV import and export). Every name starts with p10 so they never
// clash with other pieces' helpers in this package.
//
// Events and ticket types have no routes on main yet, so these tests seed them with SQL;
// users, orgs and members go through the API. The psql command comes from GATEHOUSE_PSQL
// (split on spaces; it must read SQL on stdin), or `docker compose exec -T db psql` when
// docker is installed (CI). Without either, the tests that seed skip.

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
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

// p10SQL runs sql and returns psql's unaligned, tuples-only output.
func p10SQL(t *testing.T, sql string) string {
	t.Helper()
	args := append(p10PSQLCmd(t), "-v", "ON_ERROR_STOP=1", "-qAt")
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

func p10Lit(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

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
	r := p10Rand()
	w := p10World{base: base, tok: tok, orgID: org["id"].(string), eventID: "evt_p10" + r, ttID: "tt_p10" + r}
	p10SQL(t, fmt.Sprintf(`
INSERT INTO events (id, org_id, title, timezone, starts_at, ends_at, starts_at_local, ends_at_local, status)
  VALUES ('%[2]s', '%[1]s', 'P10 Event', 'UTC', '2030-01-01T10:00Z', '2030-01-01T12:00Z',
          '2030-01-01T10:00', '2030-01-01T12:00', 'published');
INSERT INTO ticket_types (id, event_id, name, price_cents, quantity) VALUES ('%[3]s', '%[2]s', 'General', 2500, %[4]d);`,
		w.orgID, w.eventID, w.ttID, quantity))
	return w
}

// p10AddTicketType adds a ticket type to the world's event and returns its id.
func p10AddTicketType(t *testing.T, w p10World, name string, quantity int) string {
	t.Helper()
	id := "tt_p10" + p10Rand()
	p10SQL(t, fmt.Sprintf(`INSERT INTO ticket_types (id, event_id, name, price_cents, quantity) VALUES ('%s', '%s', %s, 0, %d);`,
		id, w.eventID, p10Lit(name), quantity))
	return id
}

// p10AddEvent adds another event with one ticket type named General to the world's org.
func p10AddEvent(t *testing.T, w p10World, status string) (string, string) {
	t.Helper()
	r := p10Rand()
	ev, tt := "evt_p10"+r, "tt_p10"+r
	p10SQL(t, fmt.Sprintf(`
INSERT INTO events (id, org_id, title, timezone, starts_at, ends_at, starts_at_local, ends_at_local, status)
  VALUES ('%s', '%s', 'P10 Other', 'UTC', '2030-01-01T10:00Z', '2030-01-01T12:00Z', '2030-01-01T10:00', '2030-01-01T12:00', '%s');
INSERT INTO ticket_types (id, event_id, name, price_cents, quantity) VALUES ('%s', '%s', 'General', 0, 100);`,
		ev, w.orgID, status, tt, ev))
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
	return p10SQL(t, fmt.Sprintf(`SELECT (SELECT count(*) FROM tickets WHERE event_id = '%s') || ' ' || sold || ' ' || held
		FROM ticket_types WHERE id = '%s';`, w.eventID, w.ttID))
}
