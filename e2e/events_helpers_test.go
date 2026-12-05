package e2e

// Helpers for the events and ticket types tests (piece 3). Prefixed "ev" so they never
// clash with other pieces' helpers in this package.

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

type evUser struct{ ID, Email, Token string }

func evNewUser(t *testing.T, base string) evUser {
	t.Helper()
	email := uniqEmail()
	u, tok := register(t, base, email)
	return evUser{ID: u["id"].(string), Email: email, Token: tok}
}

func evSlug() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "ev-" + hex.EncodeToString(b)
}

// evSQLGate bounds concurrent psql sessions (each may be an ssh connection).
var evSQLGate = make(chan struct{}, 4)

// evSafe is the only shape of value evSQL accepts: ids.
var evSafe = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

// evSQL runs sql on the app's database through GATEHOUSE_E2E_PSQL, a shell command that
// pipes stdin to psql (e.g. `docker compose exec -T db psql -U gatehouse -d gatehouse
// -qtA -v ON_ERROR_STOP=1`). It is test-only setup for states no merged route can reach
// yet (a cancelled event before piece 8, sold/held counters before piece 4). Skips the test when the variable is unset.
// Each $n in sql becomes args[n-1] as a quoted literal. psql over a pipe has no bind
// parameters, so this is safe only because every arg must match evSafe (no quotes, no
// spaces): anything else fails the test before it reaches the database.
func evSQL(t *testing.T, sql string, args ...string) string {
	t.Helper()
	cmd := os.Getenv("GATEHOUSE_E2E_PSQL")
	if cmd == "" {
		t.Skip("GATEHOUSE_E2E_PSQL not set: this test needs direct database setup")
	}
	for i := len(args); i >= 1; i-- { // from the highest so $1 never eats the start of $10
		if !evSafe.MatchString(args[i-1]) {
			t.Fatalf("evSQL: unsafe value %q", args[i-1])
		}
		sql = strings.ReplaceAll(sql, fmt.Sprintf("$%d", i), "'"+args[i-1]+"'")
	}
	evSQLGate <- struct{}{}
	defer func() { <-evSQLGate }()
	c := exec.Command("sh", "-c", cmd)
	c.Stdin = strings.NewReader(sql)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("psql: %v: %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

type evOrg struct{ ID, Slug string }

func evNewOrg(t *testing.T, base string, owner evUser) evOrg {
	t.Helper()
	slug := evSlug()
	r := do(t, "POST", base+"/api/orgs", owner.Token, map[string]any{"name": "Org", "slug": slug})
	if r.Status != 201 {
		t.Fatalf("create org: %d %s", r.Status, r.Body)
	}
	return evOrg{ID: r.json(t)["org"].(map[string]any)["id"].(string), Slug: slug}
}

func evAddMember(t *testing.T, base string, owner evUser, org evOrg, u evUser, role string) {
	t.Helper()
	r := do(t, "POST", base+"/api/orgs/"+org.ID+"/members", owner.Token, map[string]any{"email": u.Email, "role": role})
	if r.Status != 201 {
		t.Fatalf("add member: %d %s", r.Status, r.Body)
	}
}

// evSetup is an owner and their org.
func evSetup(t *testing.T, base string) (evUser, evOrg) {
	t.Helper()
	owner := evNewUser(t, base)
	return owner, evNewOrg(t, base, owner)
}

func evPath(org evOrg, tail ...string) string {
	p := "/api/orgs/" + org.ID + "/events"
	for _, s := range tail {
		p += "/" + s
	}
	return p
}

// evEventBody is a valid create body with overrides applied (nil deletes a key).
func evEventBody(over map[string]any) map[string]any {
	b := map[string]any{"title": "Show", "description": "A show", "timezone": "America/Toronto",
		"starts_at_local": "2027-06-01T19:00", "ends_at_local": "2027-06-01T22:00"}
	for k, v := range over {
		if v == nil {
			delete(b, k)
		} else {
			b[k] = v
		}
	}
	return b
}

func evCreateEvent(t *testing.T, base, token string, org evOrg, over map[string]any) map[string]any {
	t.Helper()
	r := do(t, "POST", base+evPath(org), token, evEventBody(over))
	if r.Status != 201 {
		t.Fatalf("create event: %d %s", r.Status, r.Body)
	}
	return r.json(t)["event"].(map[string]any)
}

func evCreateTT(t *testing.T, base, token string, org evOrg, eventID string, over map[string]any) map[string]any {
	t.Helper()
	b := map[string]any{"name": "General", "price_cents": 2500, "quantity": 10}
	for k, v := range over {
		b[k] = v
	}
	r := do(t, "POST", base+evPath(org, eventID, "ticket-types"), token, b)
	if r.Status != 201 {
		t.Fatalf("create ticket type: %d %s", r.Status, r.Body)
	}
	return r.json(t)["ticket_type"].(map[string]any)
}

func evPublish(t *testing.T, base, token string, org evOrg, eventID string) map[string]any {
	t.Helper()
	r := do(t, "POST", base+evPath(org, eventID, "publish"), token, nil)
	if r.Status != 200 {
		t.Fatalf("publish: %d %s", r.Status, r.Body)
	}
	return r.json(t)["event"].(map[string]any)
}

// evItems GETs a list and returns its items, checking the page shape.
func evItems(t *testing.T, base, path, token string) ([]map[string]any, any) {
	t.Helper()
	r := do(t, "GET", base+path, token, nil)
	if r.Status != 200 {
		t.Fatalf("GET %s: %d %s", path, r.Status, r.Body)
	}
	m := r.json(t)
	raw, ok := m["items"].([]any)
	if !ok {
		t.Fatalf("no items: %s", r.Body)
	}
	next, ok := m["next_cursor"]
	if !ok {
		t.Fatalf("no next_cursor: %s", r.Body)
	}
	out := make([]map[string]any, len(raw))
	for i, x := range raw {
		out[i] = x.(map[string]any)
	}
	return out, next
}

func evIDs(items []map[string]any) []string {
	out := make([]string, len(items))
	for i, x := range items {
		out[i] = x["id"].(string)
	}
	return out
}

func evQ(s string) string { return url.QueryEscape(s) }
