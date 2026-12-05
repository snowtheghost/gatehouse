package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

type noAuth struct{}

func (noAuth) Authenticate(context.Context, string) (httpx.Caller, error) {
	return httpx.Caller{}, apperr.UnauthenticatedErr()
}

// Every non-2xx body is the spec's JSON error. A 100 KB Authorization header must reach
// our pipeline (401 unauthenticated as JSON), not get net/http's plain-text 431.
func TestOversizedAuthorizationGetsJSONError(t *testing.T) {
	p := httpx.NewPipeline(noAuth{}, nil, nil)
	mux := http.NewServeMux()
	mux.Handle("GET /api/auth/me", p.Authed(func(c *httpx.Ctx) error { return c.JSON(200, struct{}{}) }))
	srv := newServer("127.0.0.1:0", httpx.Wrap(mux))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	defer srv.Close()

	req, _ := http.NewRequest("GET", "http://"+ln.Addr().String()+"/api/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 100<<10))
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var e struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	if resp.StatusCode != 401 || json.Unmarshal(body, &e) != nil || e.Error.Code != "unauthenticated" {
		t.Fatalf("got %d %q, want 401 with the JSON error body", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type %q", ct)
	}
}
