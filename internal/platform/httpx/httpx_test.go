package httpx

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

type fakeAuth struct{}

func (fakeAuth) Authenticate(_ context.Context, token string) (Caller, error) {
	if token == "good" || token == "staff" {
		return Caller{UserID: token}, nil
	}
	return Caller{}, apperr.UnauthenticatedErr()
}

type fakeMembers struct{}

func (fakeMembers) MemberRole(_ context.Context, orgID, userID string) (Role, error) {
	if orgID != "org_a" {
		return "", apperr.NotFoundf("org")
	}
	if userID == "staff" {
		return Staff, nil
	}
	return Owner, nil
}

func newPipeline() *Pipeline {
	return NewPipeline(fakeAuth{}, fakeMembers{}, NewCursors([]byte("test-secret")))
}

type body struct {
	Name string `json:"name"`
	N    int    `json:"n"`
}

// orgRoute: owner-only, loads {thingId} (exists only as "t1"), decodes a body, then
// fails with 409 when name == "conflict".
func orgRoute(p *Pipeline) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("POST /orgs/{orgId}/things/{thingId}", Org(p, OwnerOnly,
		func(c *Ctx) (string, error) {
			if c.PathValue("thingId") != "t1" {
				return "", apperr.NotFoundf("thing")
			}
			return "t1", nil
		},
		func(c *Ctx, thing string) error {
			var b body
			if err := c.Decode(&b); err != nil {
				return err
			}
			if b.Name == "conflict" {
				return apperr.New(apperr.SoldOut, "sold out")
			}
			return c.JSON(200, map[string]string{"thing": thing})
		}))
	return Wrap(mux)
}

func do(t *testing.T, h http.Handler, method, path, token, b string) (int, string) {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(b))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var e struct {
		Error struct{ Code string } `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &e)
	return w.Code, e.Error.Code
}

func TestPipelineOrder(t *testing.T) {
	h := orgRoute(newPipeline())
	cases := []struct {
		name, path, token, body string
		status                  int
		code                    string
	}{
		{"bad token beats unknown org", "/orgs/nope/things/x", "bad", "{", 401, "unauthenticated"},
		{"no token", "/orgs/org_a/things/t1", "", `{}`, 401, "unauthenticated"},
		{"unknown org is 404 before 403 and 400", "/orgs/nope/things/t1", "staff", "{", 404, "not_found"},
		{"unknown object is 404 before 403", "/orgs/org_a/things/x", "staff", "{", 404, "not_found"},
		{"wrong role is 403 before 400", "/orgs/org_a/things/t1", "staff", "{", 403, "forbidden"},
		{"bad body is 400 before 409", "/orgs/org_a/things/t1", "good", `{"name":1}`, 400, "validation_error"},
		{"state conflict last", "/orgs/org_a/things/t1", "good", `{"name":"conflict"}`, 409, "sold_out"},
		{"ok", "/orgs/org_a/things/t1", "good", `{"name":"x"}`, 200, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, code := do(t, h, "POST", tc.path, tc.token, tc.body)
			if st != tc.status || code != tc.code {
				t.Fatalf("got %d %q, want %d %q", st, code, tc.status, tc.code)
			}
		})
	}
}

func TestDecodeRejectsMalformed(t *testing.T) {
	h := orgRoute(newPipeline())
	big := `{"name":"` + strings.Repeat("a", 2<<20) + `"}`
	cases := map[string]struct {
		body   string
		status int
		code   string
	}{
		"bad json":      {`{"name":`, 400, "validation_error"},
		"wrong type":    {`{"n":"x"}`, 400, "validation_error"},
		"float to int":  {`{"n":1.5}`, 400, "validation_error"},
		"unknown field": {`{"name":"a","admin":true}`, 400, "validation_error"},
		"trailing":      {`{"name":"a"}{}`, 400, "validation_error"},
		"empty":         {``, 400, "validation_error"},
		"array":         {`[]`, 400, "validation_error"},
		"nul in string": {`{"name":"a\u0000b"}`, 400, "validation_error"},
		"huge string":   {big, 413, "payload_too_large"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			st, code := do(t, h, "POST", "/orgs/org_a/things/t1", "good", tc.body)
			if st != tc.status || code != tc.code {
				t.Fatalf("got %d %q, want %d %q", st, code, tc.status, tc.code)
			}
		})
	}
}

func TestRecoveryAndNotFound(t *testing.T) {
	p := newPipeline()
	mux := http.NewServeMux()
	mux.Handle("GET /boom", p.Public(func(*Ctx) error { panic("secret value") }))
	mux.Handle("/", NotFoundHandler())
	h := Wrap(mux)
	if st, code := do(t, h, "GET", "/boom", "", ""); st != 500 || code != "internal_error" {
		t.Fatalf("panic: %d %q", st, code)
	}
	if st, code := do(t, h, "GET", "/nope", "", ""); st != 404 || code != "not_found" {
		t.Fatalf("unknown route: %d %q", st, code)
	}
	if st, code := do(t, h, "GET", "/nope?q=%00", "", ""); st != 400 || code != "validation_error" {
		t.Fatalf("nul in query: %d %q", st, code)
	}
}

func TestStatusForEveryCode(t *testing.T) {
	for code, want := range map[string]int{"validation_error": 400, "unauthenticated": 401, "payment_declined": 402,
		"forbidden": 403, "not_found": 404, "ticket_void": 409, "payload_too_large": 413, "rate_limited": 429, "bogus": 500} {
		if got := StatusFor(code); got != want {
			t.Errorf("StatusFor(%s) = %d, want %d", code, got, want)
		}
	}
}

// Addendum A, "New error codes": 400 team_too_deep, team_cycle; 409 team_not_empty,
// already_member. They live in the same one table as the base codes, so WriteError answers
// each with its status and code, never 500 internal_error.
func TestAddendumATeamCodes(t *testing.T) {
	for code, want := range map[string]int{"team_too_deep": 400, "team_cycle": 400, "team_not_empty": 409, "already_member": 409} {
		if got := StatusFor(code); got != want {
			t.Errorf("StatusFor(%s) = %d, want %d", code, got, want)
		}
		rec := httptest.NewRecorder()
		WriteError(rec, httptest.NewRequest("POST", "/x", nil), apperr.New(code, "m"))
		var body errorBody
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != want || body.Error.Code != code {
			t.Errorf("WriteError(%s): %d %s", code, rec.Code, rec.Body.Bytes())
		}
	}
}

func listRoute(p *Pipeline, rows []int64) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /list", p.Public(func(c *Ctx) error {
		req, err := c.PageParams()
		if err != nil {
			return err
		}
		var out []int64
		for _, s := range rows {
			if s > req.After && len(out) < req.Fetch() {
				out = append(out, s)
			}
		}
		return c.JSON(200, NewPage(c, req, out, func(s int64) int64 { return s }))
	}))
	return mux
}

func getPage(t *testing.T, h http.Handler, q string) (int, Page[int64]) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/list"+q, nil))
	var p Page[int64]
	_ = json.Unmarshal(w.Body.Bytes(), &p)
	return w.Code, p
}

func TestPagination(t *testing.T) {
	rows := make([]int64, 130)
	for i := range rows {
		rows[i] = int64(i + 1)
	}
	h := listRoute(newPipeline(), rows)

	st, p := getPage(t, h, "")
	if st != 200 || len(p.Items) != 50 || p.NextCursor == nil || p.Items[0] != 1 {
		t.Fatalf("default page: %d len=%d", st, len(p.Items))
	}
	st, p2 := getPage(t, h, "?cursor="+*p.NextCursor+"&limit=1000")
	if st != 200 || len(p2.Items) != 80 || p2.Items[0] != 51 || p2.NextCursor != nil {
		t.Fatalf("second page: %d len=%d", st, len(p2.Items))
	}
	if _, p3 := getPage(t, h, "?limit=99999999999999999999999"); len(p3.Items) != 100 {
		t.Fatalf("huge limit: len=%d", len(p3.Items))
	}
	// the old, readable format: base64url(seq || 16-byte MAC)
	oldFormat := base64.RawURLEncoding.EncodeToString(append(binary.BigEndian.AppendUint64(nil, 5), make([]byte, 16)...))
	for _, q := range []string{"?limit=0", "?limit=-1", "?limit=abc", "?limit=", "?cursor=abc", "?cursor=", "?cursor=%zz",
		"?cursor=" + NewCursors([]byte("other")).Sign("/list", 5),
		"?cursor=" + NewCursors([]byte("test-secret")).Sign("/other-list", 5),
		"?cursor=" + oldFormat,
		"?cursor=" + *p.NextCursor + "A"} {
		if st, _ := getPage(t, Wrap(h), q); st != 400 {
			t.Errorf("%s: got %d, want 400", q, st)
		}
	}
	// empty list is [] not null
	w := httptest.NewRecorder()
	listRoute(newPipeline(), nil).ServeHTTP(w, httptest.NewRequest("GET", "/list", nil))
	if !strings.Contains(w.Body.String(), `"items":[]`) || !strings.Contains(w.Body.String(), `"next_cursor":null`) {
		t.Fatalf("empty page body %s", w.Body.String())
	}
}

// A cursor must not reveal the internal row number behind it (T6): the seq never appears
// in it, the same seq gives a new cursor each time, any changed byte is refused, it stays
// URL-safe, and it still opens after a restart (same secret, new Cursors).
func TestCursorHidesSeq(t *testing.T) {
	cs := NewCursors([]byte("test-secret"))
	const seq int64 = 0x0102030405060708
	be := binary.BigEndian.AppendUint64(nil, uint64(seq))
	le := binary.LittleEndian.AppendUint64(nil, uint64(seq))
	urlSafe := regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	seen := map[string]bool{}
	for range 100 {
		c := cs.Sign("/list", seq)
		raw, err := base64.RawURLEncoding.DecodeString(c)
		if err != nil {
			t.Fatalf("cursor %q is not base64url: %v", c, err)
		}
		if bytes.Contains(raw, be) || bytes.Contains(raw, le) || strings.Contains(c, strconv.FormatInt(seq, 10)) {
			t.Fatalf("cursor %s carries its seq in the clear", c)
		}
		if !urlSafe.MatchString(c) {
			t.Fatalf("cursor %q is not URL-safe", c)
		}
		if seen[c] {
			t.Fatalf("same cursor issued twice for one seq: %s", c)
		}
		seen[c] = true
		if got, err := cs.Verify("/list", c); err != nil || got != seq {
			t.Fatalf("Verify = %d, %v; want %d", got, err, seq)
		}
	}

	c := cs.Sign("/list", 7)
	raw, _ := base64.RawURLEncoding.DecodeString(c)
	for i := range raw {
		bad := bytes.Clone(raw)
		bad[i] ^= 1
		if _, err := cs.Verify("/list", base64.RawURLEncoding.EncodeToString(bad)); err == nil {
			t.Fatalf("cursor with byte %d changed was accepted", i)
		}
	}
	if got, err := NewCursors([]byte("test-secret")).Verify("/list", c); err != nil || got != 7 {
		t.Fatalf("after restart: Verify = %d, %v; want 7", got, err)
	}
}
