package e2e

// Webhook tests (piece 12). Two things a black-box client can't do alone go through docker:
// orgs are seeded with SQL (so these tests don't wait on the org routes), and deliveries are
// read from the test receiver's log. Start the app with e2e/compose.webhooks.yml (see that
// file), set GATEHOUSE_E2E_DOCKER to the docker command ("docker", or "ssh host docker") and
// GATEHOUSE_E2E_PROJECT to the compose project. Skipped when GATEHOUSE_E2E_DOCKER is unset.

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type whEnv struct{ base, docker, project string }

func whSetup(t *testing.T) whEnv {
	t.Helper()
	base := baseURL(t)
	docker := os.Getenv("GATEHOUSE_E2E_DOCKER")
	if docker == "" {
		t.Skip("GATEHOUSE_E2E_DOCKER not set (webhook tests seed with SQL and read the test receiver)")
	}
	project := os.Getenv("GATEHOUSE_E2E_PROJECT")
	if project == "" {
		project = "gatehouse"
	}
	return whEnv{base, docker, project}
}

// whSem bounds concurrent docker commands (each may be an ssh connection).
var whSem = make(chan struct{}, 4)

func (e whEnv) run(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	whSem <- struct{}{}
	defer func() { <-whSem }()
	for try := 1; ; try++ {
		cmd := exec.Command("sh", "-c", e.docker+" "+strings.Join(args, " "))
		cmd.Stdin = strings.NewReader(stdin)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err == nil {
			return string(out)
		}
		if cmd.ProcessState.ExitCode() != 255 || try == 5 { // 255: ssh itself failed, nothing ran
			t.Fatalf("docker %s: %v: %s", args[0], err, stderr.String())
		}
		time.Sleep(time.Duration(try) * 500 * time.Millisecond)
	}
}

func (e whEnv) sql(t *testing.T, q string) string {
	t.Helper()
	return e.run(t, q, "exec", "-i", e.project+"-db-1", "psql", "-U", "gatehouse", "-d", "gatehouse", "-v", "ON_ERROR_STOP=1", "-qtA")
}

func whRand() string {
	b := make([]byte, 10)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

type whOrg struct {
	id, owner string // owner is the owner's token
}

// org registers an owner through the API and seeds an org they own.
func (e whEnv) org(t *testing.T) whOrg {
	t.Helper()
	u, tok := register(t, e.base, uniqEmail())
	id := "org_" + whRand()
	e.sql(t, fmt.Sprintf(`INSERT INTO orgs (id, name, slug) VALUES ('%s', 'E2E', '%s');
		INSERT INTO memberships (org_id, user_id, role) VALUES ('%s', '%s', 'owner');`,
		id, strings.ReplaceAll(id, "_", "-"), id, u["id"]))
	return whOrg{id, tok}
}

func (e whEnv) member(t *testing.T, o whOrg, role string) string {
	t.Helper()
	u, tok := register(t, e.base, uniqEmail())
	e.sql(t, fmt.Sprintf(`INSERT INTO memberships (org_id, user_id, role) VALUES ('%s', '%s', '%s');`, o.id, u["id"], role))
	return tok
}

func (e whEnv) hooks(o whOrg, tail string) string {
	return e.base + "/api/orgs/" + o.id + "/webhooks" + tail
}

func (e whEnv) createHook(t *testing.T, o whOrg, url string, events ...string) (id, secret string) {
	t.Helper()
	r := do(t, "POST", e.hooks(o, ""), o.owner, map[string]any{"url": url, "events": events})
	if r.Status != 201 {
		t.Fatalf("create webhook %s: %d %s", url, r.Status, r.Body)
	}
	m := r.json(t)
	return m["webhook"].(map[string]any)["id"].(string), m["secret"].(string)
}

// enqueue writes one outbox row per event for hookID, as webhooks.Emit would inside a
// triggering transaction, and returns each row's exact body.
func (e whEnv) enqueue(t *testing.T, o whOrg, hookID string, n int) []string {
	t.Helper()
	var q strings.Builder
	var bodies []string
	for i := 0; i < n; i++ {
		evID := "whevt_" + whRand()
		body := fmt.Sprintf(`{"id":%q,"type":"order.paid","created_at":%q,"data":{"order":{"id":"ord_%s","n":%d}}}`,
			evID, time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), whRand(), i)
		bodies = append(bodies, body)
		fmt.Fprintf(&q, `INSERT INTO webhook_events (id, event_id, webhook_id, org_id, type, payload)
			VALUES ('whe_%s', '%s', '%s', '%s', 'order.paid', convert_to($b$%s$b$, 'UTF8'));`, whRand(), evID, hookID, o.id, body)
	}
	e.sql(t, q.String())
	return bodies
}

type whReq struct {
	Method      string `json:"method"`
	Path        string `json:"path"`
	ContentType string `json:"content_type"`
	Timestamp   string `json:"timestamp"`
	Signature   string `json:"signature"`
	Body        []byte `json:"body"`
	AtMS        int64  `json:"at_ms"`
}

// The receiver's log, fetched at most every 700 ms however many tests are waiting on it.
var whLog struct {
	sync.Mutex
	at   time.Time
	reqs []whReq
}

// received returns the requests the receiver got on paths under /prefix/.
func (e whEnv) received(t *testing.T, prefix string) []whReq {
	t.Helper()
	whLog.Lock()
	if time.Since(whLog.at) > 700*time.Millisecond {
		var reqs []whReq
		for _, line := range strings.Split(e.run(t, "", "logs", e.project+"-receiver-1"), "\n") {
			var r whReq
			if json.Unmarshal([]byte(line), &r) == nil && r.Path != "" {
				reqs = append(reqs, r)
			}
		}
		whLog.reqs, whLog.at = reqs, time.Now()
	}
	all := whLog.reqs
	whLog.Unlock()
	var out []whReq
	for _, r := range all {
		if strings.HasPrefix(r.Path, "/"+prefix+"/") {
			out = append(out, r)
		}
	}
	return out
}

// waitReceived waits until at least n requests arrived under prefix, or timeout.
func (e whEnv) waitReceived(t *testing.T, prefix string, n int, timeout time.Duration) []whReq {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		got := e.received(t, prefix)
		if len(got) >= n || time.Now().After(deadline) {
			return got
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func (e whEnv) deliveries(t *testing.T, o whOrg, hookID string) []map[string]any {
	t.Helper()
	r := do(t, "GET", e.hooks(o, "/"+hookID+"/deliveries"), o.owner, nil)
	if r.Status != 200 {
		t.Fatalf("deliveries: %d %s", r.Status, r.Body)
	}
	var page struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.Unmarshal(r.Body, &page)
	return page.Items
}

func statusCodes(ds []map[string]any) []any {
	var out []any
	for _, d := range ds {
		out = append(out, d["status_code"])
	}
	return out
}

// waitDeliveries waits until the deliveries list has n attempts, or timeout.
func (e whEnv) waitDeliveries(t *testing.T, o whOrg, hookID string, n int, timeout time.Duration) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		ds := e.deliveries(t, o, hookID)
		if len(ds) >= n || time.Now().After(deadline) {
			return ds
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func receiverURL(prefix, plan string) string { return "http://receiver:8080/" + prefix + "/" + plan }

// --- registration ---

func TestWebhookCreateListDelete(t *testing.T) {
	e := whSetup(t)
	o := e.org(t)
	r := do(t, "POST", e.hooks(o, ""), o.owner, map[string]any{
		"url": "https://example.com/hook", "events": []string{"order.paid", "order.refunded", "ticket.checked_in", "waitlist.promoted", "event.cancelled"}})
	if r.Status != 201 {
		t.Fatalf("create: %d %s", r.Status, r.Body)
	}
	m := r.json(t)
	secret, _ := m["secret"].(string)
	if len(secret) < 32 {
		t.Fatalf("secret too short: %q", secret)
	}
	hook := m["webhook"].(map[string]any)
	id, _ := hook["id"].(string)
	if id == "" || hook["url"] != "https://example.com/hook" || hook["org_id"] != o.id || len(hook["events"].([]any)) != 5 ||
		!strings.HasSuffix(fmt.Sprint(hook["created_at"]), "Z") {
		t.Fatalf("webhook object wrong: %s", r.Body)
	}
	if _, has := hook["secret"]; has {
		t.Fatalf("webhook object carries the secret: %s", r.Body)
	}

	list := do(t, "GET", e.hooks(o, ""), o.owner, nil)
	if list.Status != 200 || strings.Contains(string(list.Body), secret) || strings.Contains(strings.ToLower(string(list.Body)), "secret") {
		t.Fatalf("list: %d %s", list.Status, list.Body)
	}
	var page struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	_ = json.Unmarshal(list.Body, &page)
	if len(page.Items) != 1 || page.Items[0]["id"] != id || page.NextCursor != nil {
		t.Fatalf("list: %s", list.Body)
	}
	if ds := e.deliveries(t, o, id); len(ds) != 0 {
		t.Fatalf("new webhook has deliveries: %v", ds)
	}

	if d := do(t, "DELETE", e.hooks(o, "/"+id), o.owner, nil); d.Status != 204 || len(d.Body) != 0 {
		t.Fatalf("delete: %d %s", d.Status, d.Body)
	}
	expectErr(t, do(t, "DELETE", e.hooks(o, "/"+id), o.owner, nil), 404, "not_found")
	expectErr(t, do(t, "GET", e.hooks(o, "/"+id+"/deliveries"), o.owner, nil), 404, "not_found")
	if l := do(t, "GET", e.hooks(o, ""), o.owner, nil); !strings.Contains(string(l.Body), `"items":[]`) {
		t.Fatalf("list after delete: %s", l.Body)
	}
}

func TestWebhookValidation(t *testing.T) {
	e := whSetup(t)
	o := e.org(t)
	ok := "https://example.com/h"
	for _, body := range []any{
		map[string]any{},
		map[string]any{"url": ok},
		map[string]any{"events": []string{"order.paid"}},
		map[string]any{"url": ok, "events": []string{}},
		map[string]any{"url": ok, "events": nil},
		map[string]any{"url": ok, "events": []string{"order.nope"}},
		map[string]any{"url": ok, "events": []string{"order.paid", "ORDER.PAID"}},
		map[string]any{"url": ok, "events": "order.paid"},
		map[string]any{"url": ok, "events": []any{1}},
		map[string]any{"url": 5, "events": []string{"order.paid"}},
		map[string]any{"url": "", "events": []string{"order.paid"}},
		map[string]any{"url": "ftp://example.com/h", "events": []string{"order.paid"}},
		map[string]any{"url": "file:///etc/passwd", "events": []string{"order.paid"}},
		map[string]any{"url": "gopher://example.com/h", "events": []string{"order.paid"}},
		map[string]any{"url": "not a url", "events": []string{"order.paid"}},
		map[string]any{"url": "example.com/h", "events": []string{"order.paid"}},
		map[string]any{"url": "http:///h", "events": []string{"order.paid"}},
		map[string]any{"url": "https://user:pass@example.com/h", "events": []string{"order.paid"}},
		map[string]any{"url": "https://example.com:99999/h", "events": []string{"order.paid"}},
		map[string]any{"url": "https://example.com/" + strings.Repeat("a", 2100), "events": []string{"order.paid"}},
		map[string]any{"url": ok, "events": []string{"order.paid"}, "secret": "mine"},
		"not json",
		"[]",
	} {
		expectErr(t, do(t, "POST", e.hooks(o, ""), o.owner, body), 400, "validation_error")
	}
	expectErr(t, do(t, "POST", e.hooks(o, ""), o.owner, `{"url":"`+strings.Repeat("a", 2<<20)+`"}`), 413, "payload_too_large")
}

// T1: every host that is or resolves to a private, loopback, link-local, unspecified,
// multicast or metadata address is refused at registration.
func TestWebhookPrivateAddressesRefused(t *testing.T) {
	e := whSetup(t)
	o := e.org(t)
	for _, u := range []string{
		"http://127.0.0.1/h", "http://127.0.0.2:8080/h", "http://localhost/h", "http://LOCALHOST:8080/api/health",
		"http://localhost./h", "http://foo.localhost/h", "http://10.0.0.5/h", "http://172.16.0.1/h", "http://192.168.1.10/h",
		"http://100.64.0.1/h", "http://169.254.169.254/latest/meta-data/", "http://169.254.1.1/h",
		"http://metadata.google.internal/computeMetadata/v1/", "http://0.0.0.0/h", "http://224.0.0.1/h",
		"http://[::1]/h", "http://[::]/h", "http://[fd00::1]/h", "http://[fd00:ec2::254]/h", "http://[fe80::1]/h",
		"http://[ff02::1]/h", "http://[::ffff:127.0.0.1]/h", "http://[::ffff:a9fe:a9fe]/h",
		"http://2130706433/h", "http://0x7f.0.0.1/h", "http://127.1/h", "http://017700000001/h",
		"https://db:5432/", "http://app:8080/api/health", "http://receiver-private:8080/x/200", "http://receiver.:8080/x/200",
	} {
		r := do(t, "POST", e.hooks(o, ""), o.owner, map[string]any{"url": u, "events": []string{"order.paid"}})
		if r.Status != 400 || r.errCode(t) != "validation_error" {
			t.Errorf("%s: %d %s", u, r.Status, r.Body)
		}
	}
	if l := do(t, "GET", e.hooks(o, ""), o.owner, nil); !strings.Contains(string(l.Body), `"items":[]`) {
		t.Fatalf("a refused webhook was stored: %s", l.Body)
	}
}

// WEBHOOK_ALLOWED_HOSTS exempts exactly the listed name, in any case, at registration and
// at delivery; other names for the same private address stay blocked.
func TestWebhookAllowedHostExactIgnoringCase(t *testing.T) {
	e := whSetup(t)
	o := e.org(t)
	p := "allow-" + whRand()
	hook, _ := e.createHook(t, o, "http://RECEIVER:8080/"+p+"/200", "order.paid")
	e.enqueue(t, o, hook, 1)
	if got := e.waitReceived(t, p, 1, 10*time.Second); len(got) != 1 {
		t.Fatalf("allowed host got %d requests", len(got))
	}
}

func TestWebhookOwnerOnlyAndErrorOrder(t *testing.T) {
	e := whSetup(t)
	o := e.org(t)
	staff := e.member(t, o, "staff")
	_, outsider := register(t, e.base, uniqEmail())
	hook, _ := e.createHook(t, o, "https://example.com/h", "order.paid")
	other := e.org(t)
	otherHook, _ := e.createHook(t, other, "https://example.com/h", "order.paid")
	body := map[string]any{"url": "https://example.com/h2", "events": []string{"order.paid"}}

	// 401 first, even for an org that doesn't exist.
	for _, route := range [][2]string{{"GET", e.hooks(o, "")}, {"GET", e.hooks(whOrg{id: "org_nope"}, "")}, {"POST", e.hooks(o, "")},
		{"DELETE", e.hooks(o, "/"+hook)}, {"DELETE", e.hooks(o, "/wh_nope")}, {"GET", e.hooks(o, "/"+hook+"/deliveries")}} {
		expectErr(t, do(t, route[0], route[1], "", body), 401, "unauthenticated")
		expectErr(t, do(t, route[0], route[1], "bogus-token", body), 401, "unauthenticated")
	}

	// Non-members get 404 on everything, never 403.
	expectErr(t, do(t, "POST", e.hooks(o, ""), outsider, body), 404, "not_found")
	expectErr(t, do(t, "POST", e.hooks(o, ""), outsider, "not json"), 404, "not_found")
	expectErr(t, do(t, "GET", e.hooks(o, ""), outsider, nil), 404, "not_found")
	expectErr(t, do(t, "DELETE", e.hooks(o, "/"+hook), outsider, nil), 404, "not_found")
	expectErr(t, do(t, "GET", e.hooks(o, "/"+hook+"/deliveries"), outsider, nil), 404, "not_found")

	// Staff: 403 for every route, before the body is looked at; an unknown webhook is 404 first.
	expectErr(t, do(t, "POST", e.hooks(o, ""), staff, body), 403, "forbidden")
	expectErr(t, do(t, "POST", e.hooks(o, ""), staff, "not json"), 403, "forbidden")
	expectErr(t, do(t, "GET", e.hooks(o, ""), staff, nil), 403, "forbidden")
	expectErr(t, do(t, "GET", e.hooks(o, "?limit=0"), staff, nil), 403, "forbidden")
	expectErr(t, do(t, "DELETE", e.hooks(o, "/"+hook), staff, nil), 403, "forbidden")
	expectErr(t, do(t, "GET", e.hooks(o, "/"+hook+"/deliveries"), staff, nil), 403, "forbidden")
	expectErr(t, do(t, "DELETE", e.hooks(o, "/wh_nope"), staff, nil), 404, "not_found")

	// Another org's webhook through this org's path is 404, and is left alone.
	expectErr(t, do(t, "DELETE", e.hooks(o, "/"+otherHook), o.owner, nil), 404, "not_found")
	expectErr(t, do(t, "GET", e.hooks(o, "/"+otherHook+"/deliveries"), o.owner, nil), 404, "not_found")
	for _, junk := range []string{"wh_nope", "WH-X", strings.Repeat("a", 100), "%27%20or%201%3D1"} {
		expectErr(t, do(t, "DELETE", e.hooks(o, "/"+junk), o.owner, nil), 404, "not_found")
	}
	if l := do(t, "GET", e.hooks(other, ""), other.owner, nil); !strings.Contains(string(l.Body), otherHook) {
		t.Fatalf("other org's webhook was touched: %s", l.Body)
	}
	if l := do(t, "GET", e.hooks(o, ""), o.owner, nil); strings.Contains(string(l.Body), otherHook) {
		t.Fatalf("list leaks another org's webhook: %s", l.Body)
	}
}

func TestWebhookListPagination(t *testing.T) {
	e := whSetup(t)
	o := e.org(t)
	var ids []string
	for i := 0; i < 3; i++ {
		id, _ := e.createHook(t, o, fmt.Sprintf("https://example.com/h%d", i), "order.paid")
		ids = append(ids, id)
	}
	var p1, p2 struct {
		Items      []map[string]any `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	_ = json.Unmarshal(do(t, "GET", e.hooks(o, "?limit=2"), o.owner, nil).Body, &p1)
	if len(p1.Items) != 2 || p1.Items[0]["id"] != ids[0] || p1.Items[1]["id"] != ids[1] || p1.NextCursor == nil {
		t.Fatalf("page 1: %+v", p1)
	}
	_ = json.Unmarshal(do(t, "GET", e.hooks(o, "?limit=2&cursor="+*p1.NextCursor), o.owner, nil).Body, &p2)
	if len(p2.Items) != 1 || p2.Items[0]["id"] != ids[2] || p2.NextCursor != nil {
		t.Fatalf("page 2: %+v", p2)
	}
	expectErr(t, do(t, "GET", e.hooks(o, "?limit=0"), o.owner, nil), 400, "validation_error")
	expectErr(t, do(t, "GET", e.hooks(o, "?cursor=bogus"), o.owner, nil), 400, "validation_error")
	expectErr(t, do(t, "GET", e.hooks(o, "/"+ids[0]+"/deliveries?cursor=bogus"), o.owner, nil), 400, "validation_error")
	if r := do(t, "GET", e.hooks(o, "?limit=1000"), o.owner, nil); r.Status != 200 {
		t.Fatalf("limit over 100: %d", r.Status)
	}
}

// --- delivery ---

func TestWebhookDeliveryIsSignedAndRecorded(t *testing.T) {
	e := whSetup(t)
	o := e.org(t)
	p := "signed-" + whRand()
	hook, secret := e.createHook(t, o, receiverURL(p, "200"), "order.paid")
	bodies := e.enqueue(t, o, hook, 1)

	got := e.waitReceived(t, p, 1, 10*time.Second)
	if len(got) != 1 {
		t.Fatalf("got %d requests, want 1", len(got))
	}
	r := got[0]
	if r.Method != "POST" || !strings.HasPrefix(r.ContentType, "application/json") || string(r.Body) != bodies[0] {
		t.Fatalf("request wrong: %s %s %s", r.Method, r.ContentType, r.Body)
	}
	ts, err := strconv.ParseInt(r.Timestamp, 10, 64)
	if err != nil || time.Since(time.Unix(ts, 0)).Abs() > 2*time.Minute {
		t.Fatalf("timestamp %q", r.Timestamp)
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(r.Timestamp + "." + string(r.Body)))
	if want := "sha256=" + hex.EncodeToString(m.Sum(nil)); r.Signature != want {
		t.Fatalf("signature %q, want %q", r.Signature, want)
	}

	ds := e.waitDeliveries(t, o, hook, 1, 5*time.Second)
	var evID struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(r.Body, &evID)
	if len(ds) != 1 || ds[0]["status_code"] != float64(200) || ds[0]["attempt"] != float64(1) || ds[0]["event_id"] != evID.ID ||
		!strings.HasSuffix(fmt.Sprint(ds[0]["created_at"]), "Z") {
		t.Fatalf("deliveries: %v", ds)
	}
	time.Sleep(2 * time.Second)
	if n := len(e.received(t, p)); n != 1 {
		t.Fatalf("delivered %d times after success", n)
	}
}

// A non-2xx and a redirect are failures (the redirect is not followed); each retry waits
// base × 2^(attempt−1) (base 1 s here) and carries the same id; success stops retrying.
func TestWebhookRetriesWithBackoffSameIDNoRedirect(t *testing.T) {
	e := whSetup(t)
	o := e.org(t)
	p := "retry-" + whRand()
	hook, _ := e.createHook(t, o, receiverURL(p, "500,302,200"), "order.paid")
	e.enqueue(t, o, hook, 1)

	got := e.waitReceived(t, p, 3, 20*time.Second)
	if len(got) != 3 {
		t.Fatalf("got %d requests, want 3", len(got))
	}
	for _, r := range got[1:] {
		if string(r.Body) != string(got[0].Body) {
			t.Fatalf("retry body differs: %s vs %s", r.Body, got[0].Body)
		}
	}
	if gap := got[1].AtMS - got[0].AtMS; gap < 900 {
		t.Errorf("first retry after %d ms, want about 1000", gap)
	}
	if gap := got[2].AtMS - got[1].AtMS; gap < 1900 {
		t.Errorf("second retry after %d ms, want about 2000", gap)
	}
	if ds := e.waitDeliveries(t, o, hook, 3, 5*time.Second); fmt.Sprint(statusCodes(ds)) != "[500 302 200]" {
		t.Fatalf("deliveries: %v", statusCodes(ds))
	}
	time.Sleep(4500 * time.Millisecond)
	if n := len(e.received(t, p)); n != 3 {
		t.Fatalf("%d requests after success, want 3", n)
	}
	if n := len(e.received(t, "redirected/"+p)); n != 0 {
		t.Fatalf("redirect followed")
	}
}

func TestWebhookStopsAfterFiveAttempts(t *testing.T) {
	e := whSetup(t)
	o := e.org(t)
	p := "five-" + whRand()
	hook, _ := e.createHook(t, o, receiverURL(p, "500,500,500,500,500,500,500"), "order.paid")
	e.enqueue(t, o, hook, 1)
	got := e.waitReceived(t, p, 5, 30*time.Second) // 1 + 2 + 4 + 8 s of waits
	if len(got) != 5 {
		t.Fatalf("got %d requests, want 5", len(got))
	}
	time.Sleep(18 * time.Second) // a sixth would come 16 s after the fifth
	if n := len(e.received(t, p)); n != 5 {
		t.Fatalf("%d attempts, want 5", n)
	}
	if ds := e.deliveries(t, o, hook); fmt.Sprint(statusCodes(ds)) != "[500 500 500 500 500]" {
		t.Fatalf("deliveries: %v", statusCodes(ds))
	}
}

// No response within 5 s is a failure with status_code null, then retried.
func TestWebhookTimeoutIsAFailure(t *testing.T) {
	e := whSetup(t)
	o := e.org(t)
	p := "slow-" + whRand()
	hook, _ := e.createHook(t, o, receiverURL(p, "sleep,200"), "order.paid")
	e.enqueue(t, o, hook, 1)
	ds := e.waitDeliveries(t, o, hook, 2, 20*time.Second)
	if fmt.Sprint(statusCodes(ds)) != "[<nil> 200]" {
		t.Fatalf("deliveries: %v", statusCodes(ds))
	}
	if !strings.Contains(string(do(t, "GET", e.hooks(o, "/"+hook+"/deliveries"), o.owner, nil).Body), `"status_code":null`) {
		t.Fatal("no-response attempt must have status_code null")
	}
}

// T1 at delivery: a stored URL whose host resolves to a private address (as after DNS
// rebinding) is never connected to; each attempt is a failure with no response.
func TestWebhookPrivateAddressBlockedAtDelivery(t *testing.T) {
	e := whSetup(t)
	o := e.org(t)
	p := "rebind-" + whRand()
	hook := "wh_" + whRand()
	e.sql(t, fmt.Sprintf(`INSERT INTO webhooks (id, org_id, url, events, secret)
		VALUES ('%s', '%s', 'http://receiver-private:8080/%s/200', '{order.paid}', 's');`, hook, o.id, p))
	e.enqueue(t, o, hook, 1)
	ds := e.waitDeliveries(t, o, hook, 2, 15*time.Second)
	if fmt.Sprint(statusCodes(ds)) != "[<nil> <nil>]" {
		t.Fatalf("deliveries: %v", statusCodes(ds))
	}
	if n := len(e.received(t, p)); n != 0 {
		t.Fatalf("private address reached %d times", n)
	}
}

func TestWebhookDeleteStopsDeliveries(t *testing.T) {
	e := whSetup(t)
	o := e.org(t)
	p := "deleted-" + whRand()
	hook, _ := e.createHook(t, o, receiverURL(p, "500,500,500,500,500"), "order.paid")
	e.enqueue(t, o, hook, 1)
	if got := e.waitReceived(t, p, 1, 10*time.Second); len(got) < 1 {
		t.Fatal("first attempt never came")
	}
	if r := do(t, "DELETE", e.hooks(o, "/"+hook), o.owner, nil); r.Status != 204 {
		t.Fatalf("delete: %d %s", r.Status, r.Body)
	}
	time.Sleep(time.Second) // let the log catch up with anything sent before the delete
	before := len(e.received(t, p))
	time.Sleep(9 * time.Second) // without the delete, retries 3 to 5 would come within 4 s and 8 s
	if after := len(e.received(t, p)); after != before || after >= 5 {
		t.Fatalf("%d requests before, %d after delete", before, after)
	}
}

// Exactly one delivery per webhook per event, with the app's workers racing over 40 rows.
func TestWebhookExactlyOnceUnderConcurrency(t *testing.T) {
	e := whSetup(t)
	o := e.org(t)
	p := "once-" + whRand()
	hookA, _ := e.createHook(t, o, receiverURL(p, "a"), "order.paid")
	hookB, _ := e.createHook(t, o, receiverURL(p, "b"), "order.paid")
	e.enqueue(t, o, hookA, 20)
	e.enqueue(t, o, hookB, 20)
	e.waitReceived(t, p, 40, 30*time.Second)
	time.Sleep(2 * time.Second)
	got := e.received(t, p)
	seen := map[string]int{}
	for _, r := range got {
		var b struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(r.Body, &b)
		seen[r.Path+" "+b.ID]++
	}
	if len(got) != 40 || len(seen) != 40 {
		t.Fatalf("%d requests, %d distinct (webhook, event) pairs, want 40 and 40", len(got), len(seen))
	}
}
