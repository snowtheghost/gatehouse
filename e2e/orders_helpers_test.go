package e2e

// Helpers for the order tests (piece 4). Prefixed "ord" so they never clash with other
// pieces' helpers in this package. Events and ticket types are set up through the API.

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// ordSend is one request with an optional Idempotency-Key. It never touches t, so it is
// safe from many goroutines at once.
func ordSend(method, url, token, key string, body any) (resp, error) {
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
		return resp{}, err
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	res, err := httpc.Do(req)
	if err != nil {
		return resp{}, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	return resp{res.StatusCode, res.Header, b}, err
}

// ordPost creates an order: POST /api/events/{eventID}/orders with the key and body.
func ordPost(t *testing.T, base, token, eventID, key string, body any) resp {
	t.Helper()
	r, err := ordSend("POST", base+"/api/events/"+eventID+"/orders", token, key, body)
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	if r.Status >= 500 {
		t.Errorf("create order: server error %d: %s", r.Status, r.Body)
	}
	return r
}

func ordKey() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "key-" + hex.EncodeToString(b)
}

// ordItems is the body {"items": [{ticket_type_id, quantity}, ...]} from id, quantity pairs.
func ordItems(pairs ...any) map[string]any {
	var lines []map[string]any
	for i := 0; i+1 < len(pairs); i += 2 {
		lines = append(lines, map[string]any{"ticket_type_id": pairs[i], "quantity": pairs[i+1]})
	}
	return map[string]any{"items": lines}
}

// ordCreated checks a 201 and returns its order and tickets.
func ordCreated(t *testing.T, r resp) (map[string]any, []any) {
	t.Helper()
	if r.Status != 201 {
		t.Fatalf("create order: %d %s", r.Status, r.Body)
	}
	m := r.json(t)
	o, ok := m["order"].(map[string]any)
	tickets, ok2 := m["tickets"].([]any)
	if !ok || !ok2 {
		t.Fatalf("not {order, tickets}: %s", r.Body)
	}
	return o, tickets
}

type ordWorld struct {
	base    string
	ownerID string
	owner   string // owner's token
	orgID   string
	eventID string
	ttID    string
}

// ordNewEvent creates an event in orgID (body overrides in over) and returns its id.
func ordNewEvent(t *testing.T, base, token, orgID string, over map[string]any) string {
	t.Helper()
	b := map[string]any{"title": "Show", "description": "A show", "timezone": "America/Toronto",
		"starts_at_local": "2027-06-01T19:00", "ends_at_local": "2027-06-01T22:00"}
	for k, v := range over {
		b[k] = v
	}
	r := do(t, "POST", base+"/api/orgs/"+orgID+"/events", token, b)
	if r.Status != 201 {
		t.Fatalf("create event: %d %s", r.Status, r.Body)
	}
	return r.json(t)["event"].(map[string]any)["id"].(string)
}

// ordNewTT adds a ticket type (price 2500, quantity 10 unless over says otherwise).
func ordNewTT(t *testing.T, base, token, orgID, eventID string, over map[string]any) string {
	t.Helper()
	b := map[string]any{"name": "General", "price_cents": 2500, "quantity": 10}
	for k, v := range over {
		b[k] = v
	}
	r := do(t, "POST", base+"/api/orgs/"+orgID+"/events/"+eventID+"/ticket-types", token, b)
	if r.Status != 201 {
		t.Fatalf("create ticket type: %d %s", r.Status, r.Body)
	}
	return r.json(t)["ticket_type"].(map[string]any)["id"].(string)
}

func ordPublish(t *testing.T, base, token, orgID, eventID string) {
	t.Helper()
	r := do(t, "POST", base+"/api/orgs/"+orgID+"/events/"+eventID+"/publish", token, nil)
	if r.Status != 200 {
		t.Fatalf("publish: %d %s", r.Status, r.Body)
	}
}

// ordNewWorld is an owner, their org and a published event with one ticket type (tt
// overrides the ticket type body).
func ordNewWorld(t *testing.T, base string, tt map[string]any) ordWorld {
	t.Helper()
	ownerID, _, tok := newUser(t, base)
	orgID := createOrg(t, base, tok)["id"].(string)
	eventID := ordNewEvent(t, base, tok, orgID, nil)
	ttID := ordNewTT(t, base, tok, orgID, eventID, tt)
	ordPublish(t, base, tok, orgID, eventID)
	return ordWorld{base: base, ownerID: ownerID, owner: tok, orgID: orgID, eventID: eventID, ttID: ttID}
}

// ordRemaining reads a ticket type's remaining from the public event detail.
func ordRemaining(t *testing.T, base, eventID, ttID string) int {
	t.Helper()
	r := do(t, "GET", base+"/api/events/"+eventID, "", nil)
	if r.Status != 200 {
		t.Fatalf("event detail: %d %s", r.Status, r.Body)
	}
	for _, x := range r.json(t)["ticket_types"].([]any) {
		if tt := x.(map[string]any); tt["id"] == ttID {
			return int(tt["remaining"].(float64))
		}
	}
	t.Fatalf("ticket type %s not in event %s", ttID, eventID)
	return 0
}

// ordGet GETs path and checks 200.
func ordGet(t *testing.T, base, path, token string) map[string]any {
	t.Helper()
	r := do(t, "GET", base+path, token, nil)
	if r.Status != 200 {
		t.Fatalf("GET %s: %d %s", path, r.Status, r.Body)
	}
	return r.json(t)
}

// ordParallel runs n calls of f at once and returns their results in order.
func ordParallel(n int, f func(i int) (resp, error)) ([]resp, []error) {
	rs, errs := make([]resp, n), make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			rs[i], errs[i] = f(i)
		}(i)
	}
	close(start)
	wg.Wait()
	return rs, errs
}

// ordSQLGate bounds concurrent psql sessions (each may be an ssh connection).
var ordSQLGate = make(chan struct{}, 4)

// ordSafe is the only shape of value ordSQL accepts: ids.
var ordSafe = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

// ordSQL runs sql on the app's database through GATEHOUSE_E2E_PSQL, a shell command that
// pipes stdin to psql (e.g. `docker compose exec -T db psql -U gatehouse -d gatehouse
// -qtA -v ON_ERROR_STOP=1`). Test-only, for what no merged route can do or show yet (a
// cancelled event, a waitlist entry, outbox and ledger rows). Skips the test when unset.
// Each $n in sql becomes args[n-1] as a quoted literal. psql over a pipe has no bind
// parameters, so this is safe only because every arg must match ordSafe (no quotes, no
// spaces): anything else fails the test before it reaches the database.
func ordSQL(t *testing.T, sql string, args ...string) string {
	t.Helper()
	cmd := os.Getenv("GATEHOUSE_E2E_PSQL")
	if cmd == "" {
		t.Skip("GATEHOUSE_E2E_PSQL not set: this test needs direct database access")
	}
	for i := len(args); i >= 1; i-- { // from the highest so $1 never eats the start of $10
		if !ordSafe.MatchString(args[i-1]) {
			t.Fatalf("ordSQL: unsafe value %q", args[i-1])
		}
		sql = strings.ReplaceAll(sql, fmt.Sprintf("$%d", i), "'"+args[i-1]+"'")
	}
	ordSQLGate <- struct{}{}
	defer func() { <-ordSQLGate }()
	c := exec.Command("sh", "-c", cmd)
	c.Stdin = strings.NewReader(sql)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("psql: %v: %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func ordSQLInt(t *testing.T, sql string, args ...string) int {
	t.Helper()
	out := ordSQL(t, sql, args...)
	n, err := strconv.Atoi(out)
	if err != nil {
		t.Fatalf("psql: not a number: %q", out)
	}
	return n
}

// ordHoldSeconds is ORDER_HOLD_SECONDS the app under test was started with (default 600).
func ordHoldSeconds() int {
	if n, err := strconv.Atoi(os.Getenv("ORDER_HOLD_SECONDS")); err == nil {
		return n
	}
	return 600
}
