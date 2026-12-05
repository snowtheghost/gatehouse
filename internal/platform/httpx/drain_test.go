package httpx

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A client that sends the whole body before reading (like Python's urllib) must get the
// 4xx, not a connection reset, when the server answers without reading a 2 MB body.
func TestLargeUnreadBodyGetsAResponseNotAReset(t *testing.T) {
	p := newPipeline()
	mux := http.NewServeMux()
	mux.Handle("POST /orgs/{orgId}/things/{thingId}", orgRoute(p))
	mux.Handle("/", NotFoundHandler())
	srv := httptest.NewServer(Wrap(mux))
	defer srv.Close()

	body := `{"name":"` + strings.Repeat("x", 2_000_000) + `"}`
	for _, tc := range []struct {
		path, token string
		want        int
	}{
		{"/nope", "", 404},                     // unknown route: body never read
		{"/orgs/org_a/things/t1", "", 401},     // 401 before decode
		{"/orgs/org_a/things/t1", "good", 413}, // decode stops at 1 MB
	} {
		conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		auth := ""
		if tc.token != "" {
			auth = "Authorization: Bearer " + tc.token + "\r\n"
		}
		req := fmt.Sprintf("POST %s HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\n%sContent-Length: %d\r\n\r\n%s",
			tc.path, auth, len(body), body)
		if _, err := conn.Write([]byte(req)); err != nil {
			t.Fatalf("%s: write failed (server stopped reading): %v", tc.path, err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatalf("%s: read failed: %v", tc.path, err)
		}
		if resp.StatusCode != tc.want {
			t.Fatalf("%s: status %d, want %d", tc.path, resp.StatusCode, tc.want)
		}
		conn.Close()
	}
}
