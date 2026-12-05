// Package e2e holds black-box tests against a running app. They are skipped unless
// GATEHOUSE_URL is set (scripts/test.sh sets it to http://localhost:8080). Every test
// uses fresh random emails, so tests run in parallel on one database.
package e2e

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

const password = "correct horse battery"

var httpc = &http.Client{
	Timeout:       30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func baseURL(t *testing.T) string {
	t.Helper()
	u := strings.TrimRight(os.Getenv("GATEHOUSE_URL"), "/")
	if u == "" {
		t.Skip("GATEHOUSE_URL not set")
	}
	t.Parallel()
	return u
}

type resp struct {
	Status int
	Header http.Header
	Body   []byte
}

func (r resp) json(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Body, &m); err != nil {
		t.Fatalf("status %d, body is not a JSON object: %q", r.Status, r.Body)
	}
	return m
}

func (r resp) errCode(t *testing.T) string {
	t.Helper()
	e, ok := r.json(t)["error"].(map[string]any)
	if !ok {
		t.Fatalf("status %d, no error object: %s", r.Status, r.Body)
	}
	if _, ok := e["message"].(string); !ok {
		t.Fatalf("error without message: %s", r.Body)
	}
	code, _ := e["code"].(string)
	return code
}

// do sends body as-is when it is []byte or string, else JSON-encodes it.
func do(t *testing.T, method, url, token string, body any) resp {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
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

// expectErr checks status and error code.
func expectErr(t *testing.T, r resp, status int, code string) {
	t.Helper()
	if r.Status != status {
		t.Fatalf("status %d, want %d: %s", r.Status, status, r.Body)
	}
	if got := r.errCode(t); got != code {
		t.Fatalf("code %q, want %q", got, code)
	}
}

func uniqEmail() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "e2e-" + hex.EncodeToString(b) + "@example.com"
}

func register(t *testing.T, base, email string) (map[string]any, string) {
	t.Helper()
	r := do(t, "POST", base+"/api/auth/register", "", map[string]string{"email": email, "password": password, "name": "Test"})
	if r.Status != 201 {
		t.Fatalf("register: %d %s", r.Status, r.Body)
	}
	m := r.json(t)
	return m["user"].(map[string]any), m["token"].(string)
}

func login(t *testing.T, base, email, pw string) resp {
	t.Helper()
	return do(t, "POST", base+"/api/auth/login", "", map[string]string{"email": email, "password": pw})
}

// doHeader sends GET url with a raw Authorization header.
func doHeader(t *testing.T, url, authorization string) resp {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Authorization", authorization)
	res, err := httpc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{res.StatusCode, res.Header, b}
}
