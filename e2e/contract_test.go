package e2e

import (
	"regexp"
	"strings"
	"testing"
)

var tsRe = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$`)

func TestHealth(t *testing.T) {
	base := baseURL(t)
	r := do(t, "GET", base+"/api/health", "", nil)
	if r.Status != 200 || strings.TrimSpace(string(r.Body)) != `{"status":"ok"}` {
		t.Fatalf("health: %d %s", r.Status, r.Body)
	}
	if !strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("content type %q", r.Header.Get("Content-Type"))
	}
}

func TestUnknownRouteIs404JSON(t *testing.T) {
	base := baseURL(t)
	expectErr(t, do(t, "GET", base+"/api/nope", "", nil), 404, "not_found")
	expectErr(t, do(t, "GET", base+"/nope", "", nil), 404, "not_found")
}

func TestInvalidCharactersInURLAre400(t *testing.T) {
	base := baseURL(t)
	expectErr(t, do(t, "GET", base+"/api/me?x=%00", "", nil), 400, "validation_error")
	expectErr(t, do(t, "GET", base+"/api/nope%00", "", nil), 400, "validation_error")
	expectErr(t, do(t, "GET", base+"/api/me?cursor=%zz", "", nil), 400, "validation_error")
}

func TestNosniffOnEveryResponse(t *testing.T) {
	base := baseURL(t)
	if h := do(t, "GET", base+"/api/health", "", nil).Header.Get("X-Content-Type-Options"); h != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", h)
	}
}

// Malformed bodies on every route that takes one: always 4xx with the error body, never 500.
func TestMalformedBodiesNever500(t *testing.T) {
	base := baseURL(t)
	huge := `{"email":"a@b.co","password":"` + strings.Repeat("x", 2<<20) + `","name":"n"}`
	cases := []struct {
		name   string
		body   any
		status int
		code   string
	}{
		{"bad json", `{"email":`, 400, "validation_error"},
		{"not json", `hello`, 400, "validation_error"},
		{"empty", ``, 400, "validation_error"},
		{"array", `[]`, 400, "validation_error"},
		{"string", `"x"`, 400, "validation_error"},
		{"number", `7`, 400, "validation_error"},
		{"null", `null`, 400, "validation_error"},
		{"wrong types", `{"email":5,"password":["x"],"name":{}}`, 400, "validation_error"},
		{"null fields", `{"email":null,"password":null,"name":null}`, 400, "validation_error"},
		{"unknown field", `{"email":"a@b.co","password":"0123456789","name":"n","admin":true}`, 400, "validation_error"},
		{"trailing data", `{"email":"a@b.co","password":"0123456789","name":"n"} {}`, 400, "validation_error"},
		{"nul in string", `{"email":"a@b.co","password":"0123456789","name":"a\u0000b"}`, 400, "validation_error"},
		{"2 MB string", huge, 413, "payload_too_large"},
	}
	for _, path := range []string{"/api/auth/register", "/api/auth/login"} {
		for _, tc := range cases {
			r := do(t, "POST", base+path, "", tc.body)
			if r.Status != tc.status || r.errCode(t) != tc.code {
				t.Errorf("%s %s: got %d %s, want %d %s", path, tc.name, r.Status, r.Body, tc.status, tc.code)
			}
		}
	}
}

func TestTimestampsAreUTCMillisZ(t *testing.T) {
	base := baseURL(t)
	u, _ := register(t, base, uniqEmail())
	if ts, _ := u["created_at"].(string); !tsRe.MatchString(ts) {
		t.Fatalf("created_at %q", ts)
	}
}
