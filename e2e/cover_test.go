package e2e

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// Cover images (piece 11): PUT /api/orgs/{orgId}/events/{eventId}/cover and
// GET /api/events/{eventId}/cover.

const coverMax = 5_242_880

var (
	coverPNG  = append([]byte("\x89PNG\r\n\x1a\n"), []byte("\x00\x00\x00\rIHDR png body")...)
	coverJPEG = append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, []byte("\x00\x10JFIF jpeg body\xff\xd9")...)
)

// coverSQL runs query against the app's database. It seeds events directly until the
// events routes exist (piece 3). GATEHOUSE_PSQL is a shell command that reads SQL on stdin
// (e.g. ssh to the docker host + docker exec psql); the default is the local compose db.
//
// psql over docker exec takes no bind parameters, so $1..$n are replaced by args quoted as
// literals. Safe: every arg must match [a-z0-9_-]+ (test-made ids, API-issued org ids,
// constant statuses) or the test fails before any SQL runs.
func coverSQL(t *testing.T, query string, args ...string) {
	t.Helper()
	for i := len(args); i >= 1; i-- { // descending, so $1 never matches inside $10
		if !coverSafeArg.MatchString(args[i-1]) {
			t.Fatalf("seed arg %q is not [a-z0-9_-]+", args[i-1])
		}
		query = strings.ReplaceAll(query, fmt.Sprintf("$%d", i), "'"+args[i-1]+"'")
	}
	cmd := os.Getenv("GATEHOUSE_PSQL")
	if cmd == "" {
		if _, err := exec.LookPath("docker"); err != nil {
			t.Skip("GATEHOUSE_PSQL not set and no docker: cannot seed events")
		}
		cmd = "docker compose exec -T db psql -U gatehouse -d gatehouse -v ON_ERROR_STOP=1 -q"
	}
	c := exec.Command("sh", "-c", cmd)
	c.Stdin = strings.NewReader(query)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("seed sql: %v: %s", err, out)
	}
}

var coverSafeArg = regexp.MustCompile(`^[a-z0-9_-]+$`)

type coverWorld struct {
	base, org, event, owner string // owner is the owner's token
}

// coverSetup registers an owner, creates their org through the API and seeds one event in status.
func coverSetup(t *testing.T, base, status string) coverWorld {
	t.Helper()
	_, _, tok := newUser(t, base)
	b := make([]byte, 13)
	_, _ = rand.Read(b)
	w := coverWorld{base: base, org: createOrg(t, base, tok)["id"].(string), event: "evt_" + hex.EncodeToString(b), owner: tok}
	coverSQL(t, `INSERT INTO events (id, org_id, title, timezone, starts_at, ends_at, starts_at_local, ends_at_local, status)
VALUES ($1, $2, 'Show', 'UTC', '2027-06-01T19:00Z', '2027-06-01T22:00Z', '2027-06-01T19:00', '2027-06-01T22:00', $3);`,
		w.event, w.org, status)
	return w
}

func (w coverWorld) setStatus(t *testing.T, status string) {
	t.Helper()
	coverSQL(t, `UPDATE events SET status = $1 WHERE id = $2;`, status, w.event)
}

// member registers a user and adds them to w's org with role; returns their token.
func (w coverWorld) member(t *testing.T, role string) string {
	t.Helper()
	_, email, tok := newUser(t, w.base)
	addMember(t, w.base, w.owner, w.org, email, role)
	return tok
}

func (w coverWorld) path() string {
	return w.base + "/api/orgs/" + w.org + "/events/" + w.event + "/cover"
}

// multipartBody builds a multipart/form-data body with one file part.
func coverMultipart(field, filename, ctype string, content []byte) ([]byte, string) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, field, filename))
	h.Set("Content-Type", ctype)
	part, _ := mw.CreatePart(h)
	_, _ = part.Write(content)
	_ = mw.Close()
	return buf.Bytes(), mw.FormDataContentType()
}

func coverRawPut(t *testing.T, url, token, ctype string, body []byte) resp {
	t.Helper()
	req, err := http.NewRequest("PUT", url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := httpc.Do(req)
	if err != nil {
		t.Fatalf("PUT %s: %v", url, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 500 {
		t.Errorf("PUT %s: server error %d: %s", url, res.StatusCode, b)
	}
	return resp{res.StatusCode, res.Header, b}
}

func coverPut(t *testing.T, url, token, filename, ctype string, content []byte) resp {
	t.Helper()
	body, mct := coverMultipart("file", filename, ctype, content)
	return coverRawPut(t, url, token, mct, body)
}

func coverGet(t *testing.T, w coverWorld) resp {
	t.Helper()
	return do(t, "GET", w.base+"/api/events/"+w.event+"/cover", "", nil)
}

func coverExpect(t *testing.T, w coverWorld, ctype string, content []byte) {
	t.Helper()
	r := coverGet(t, w)
	if r.Status != 200 {
		t.Fatalf("GET cover: %d %s", r.Status, r.Body)
	}
	if got := r.Header.Get("Content-Type"); got != ctype {
		t.Fatalf("Content-Type %q, want %q", got, ctype)
	}
	if r.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing X-Content-Type-Options: nosniff")
	}
	if !bytes.Equal(r.Body, content) {
		t.Fatalf("served %d bytes, want the %d bytes uploaded", len(r.Body), len(content))
	}
}

func TestCoverDetectedByContentServedAndReplaced(t *testing.T) {
	base := baseURL(t)
	w := coverSetup(t, base, "published")
	r := coverPut(t, w.path(), w.owner, "notes.txt", "text/plain", coverPNG)
	if r.Status != 200 {
		t.Fatalf("PUT png: %d %s", r.Status, r.Body)
	}
	if got := r.json(t)["cover_url"]; got != "/api/events/"+w.event+"/cover" {
		t.Fatalf("cover_url %v", got)
	}
	coverExpect(t, w, "image/png", coverPNG)

	r = coverPut(t, w.path(), w.owner, "x.png", "image/png", coverJPEG)
	if r.Status != 200 {
		t.Fatalf("PUT jpeg: %d %s", r.Status, r.Body)
	}
	coverExpect(t, w, "image/jpeg", coverJPEG)
}

func TestCoverRejectsAnythingButPNGAndJPEG(t *testing.T) {
	base := baseURL(t)
	w := coverSetup(t, base, "published")
	if r := coverPut(t, w.path(), w.owner, "c.png", "image/png", coverPNG); r.Status != 200 {
		t.Fatalf("PUT png: %d %s", r.Status, r.Body)
	}
	for name, content := range map[string][]byte{
		"gif":               []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00"),
		"svg":               []byte("<svg xmlns='http://www.w3.org/2000/svg'><script>alert(1)</script></svg>"),
		"html":              []byte("<html><script>alert(1)</script></html>"),
		"empty":             {},
		"png magic cut":     coverPNG[:7],
		"jpeg magic cut":    coverJPEG[:2],
		"png magic shifted": append([]byte(" "), coverPNG...),
	} {
		t.Run(name, func(t *testing.T) {
			expectErr(t, coverPut(t, w.path(), w.owner, "c.png", "image/png", content), 400, "unsupported_media_type")
		})
	}
	coverExpect(t, w, "image/png", coverPNG)
}

func TestCoverSizeLimit(t *testing.T) {
	base := baseURL(t)
	w := coverSetup(t, base, "published")
	exact := append(bytes.Clone(coverPNG), bytes.Repeat([]byte{'x'}, coverMax-len(coverPNG))...)
	if r := coverPut(t, w.path(), w.owner, "big.png", "image/png", exact); r.Status != 200 {
		t.Fatalf("PUT exactly 5,242,880 bytes: %d %s", r.Status, r.Body)
	}
	coverExpect(t, w, "image/png", exact)
	expectErr(t, coverPut(t, w.path(), w.owner, "big.png", "image/png", append(exact, 'x')), 413, "payload_too_large")
	expectErr(t, coverPut(t, w.path(), w.owner, "big.png", "image/png", bytes.Repeat(exact, 2)), 413, "payload_too_large")
	coverExpect(t, w, "image/png", exact)
}

func TestCoverOnlyServedForPublishedEventsWithACover(t *testing.T) {
	base := baseURL(t)
	draft := coverSetup(t, base, "draft")
	if r := coverPut(t, draft.path(), draft.owner, "c.png", "image/png", coverPNG); r.Status != 200 {
		t.Fatalf("PUT on draft: %d %s", r.Status, r.Body)
	}
	expectErr(t, coverGet(t, draft), 404, "not_found")

	draft.setStatus(t, "published")
	coverExpect(t, draft, "image/png", coverPNG)

	draft.setStatus(t, "cancelled")
	expectErr(t, coverGet(t, draft), 404, "not_found")

	noCover := coverSetup(t, base, "published")
	expectErr(t, coverGet(t, noCover), 404, "not_found")

	for _, id := range []string{"evt_doesnotexist", "NOT-AN-ID", strings.Repeat("a", 100)} {
		expectErr(t, do(t, "GET", base+"/api/events/"+id+"/cover", "", nil), 404, "not_found")
	}
}

func TestCoverUploadAccessAndErrorOrder(t *testing.T) {
	base := baseURL(t)
	w := coverSetup(t, base, "published")
	other := coverSetup(t, base, "published")
	_, stranger := register(t, base, uniqEmail())
	staff := w.member(t, "staff")
	notMultipart := []byte(`{"file":"x"}`)

	// 401 before anything.
	expectErr(t, coverPut(t, w.path(), "", "c.png", "image/png", coverPNG), 401, "unauthenticated")
	expectErr(t, coverPut(t, base+"/api/orgs/org_nope/events/evt_nope/cover", "bad-token", "c.png", "image/png", coverPNG), 401, "unauthenticated")

	// 404 for a non-member, even with a bad body; and for another org's event.
	expectErr(t, coverPut(t, w.path(), stranger, "c.png", "image/png", coverPNG), 404, "not_found")
	expectErr(t, coverRawPut(t, w.path(), stranger, "application/json", notMultipart), 404, "not_found")
	cross := w.base + "/api/orgs/" + w.org + "/events/" + other.event + "/cover"
	expectErr(t, coverPut(t, cross, w.owner, "c.png", "image/png", coverPNG), 404, "not_found")
	expectErr(t, coverPut(t, w.base+"/api/orgs/"+w.org+"/events/evt_nope/cover", w.owner, "c.png", "image/png", coverPNG), 404, "not_found")
	expectErr(t, coverGet(t, other), 404, "not_found") // the cross-org upload changed nothing

	// A multipart body without a usable file field is 400 validation_error.
	expectErr(t, coverRawPut(t, w.path(), w.owner, "multipart/form-data", notMultipart), 400, "validation_error")
	body, mct := coverMultipart("image", "c.png", "image/png", coverPNG)
	expectErr(t, coverRawPut(t, w.path(), w.owner, mct, body), 400, "validation_error")
	expectErr(t, coverRawPut(t, w.path(), w.owner, mct, body[:len(body)/2]), 400, "validation_error")

	// D7: any body that is not multipart/form-data is 400 validation_error, whatever its bytes.
	expectErr(t, coverRawPut(t, w.path(), w.owner, "application/json", notMultipart), 400, "validation_error")
	expectErr(t, coverRawPut(t, w.path(), w.owner, "", nil), 400, "validation_error")
	expectErr(t, coverRawPut(t, w.path(), w.owner, "image/png", []byte("GIF89a")), 400, "validation_error")
	expectErr(t, coverRawPut(t, w.path(), w.owner, "application/octet-stream", coverPNG), 400, "validation_error")
	expectErr(t, coverGet(t, w), 404, "not_found") // nothing was stored

	// Staff may upload.
	if r := coverPut(t, w.path(), staff, "c.jpg", "image/jpeg", coverJPEG); r.Status != 200 {
		t.Fatalf("staff PUT: %d %s", r.Status, r.Body)
	}
	coverExpect(t, w, "image/jpeg", coverJPEG)
}

// D7: the spec defines the body as multipart/form-data with a `file` field. A raw file body
// (any Content-Type) or a multipart body without `file` is 400 validation_error and stores nothing.
func TestCoverBodyMustBeMultipartWithAFileField(t *testing.T) {
	base := baseURL(t)
	w := coverSetup(t, base, "published")
	for _, ctype := range []string{"image/png", "image/jpeg", "application/octet-stream", ""} {
		t.Run("raw png as "+ctype, func(t *testing.T) {
			expectErr(t, coverRawPut(t, w.path(), w.owner, ctype, coverPNG), 400, "validation_error")
		})
	}
	expectErr(t, coverRawPut(t, w.path(), w.owner, "image/jpeg", coverJPEG), 400, "validation_error")
	expectErr(t, coverRawPut(t, w.path(), w.owner, "application/json", []byte(`{"file":"x"}`)), 400, "validation_error")
	body, mct := coverMultipart("picture", "c.png", "image/png", coverPNG)
	expectErr(t, coverRawPut(t, w.path(), w.owner, mct, body), 400, "validation_error")
	expectErr(t, coverGet(t, w), 404, "not_found") // nothing was stored

	if r := coverPut(t, w.path(), w.owner, "c.png", "image/png", coverPNG); r.Status != 200 {
		t.Fatalf("multipart PNG: %d %s", r.Status, r.Body)
	}
	coverExpect(t, w, "image/png", coverPNG)
}

func TestCoverUploadOnCancelledEventIs409(t *testing.T) {
	base := baseURL(t)
	w := coverSetup(t, base, "cancelled")
	expectErr(t, coverPut(t, w.path(), w.owner, "c.png", "image/png", coverPNG), 409, "event_cancelled")
	expectErr(t, coverPut(t, w.path(), w.owner, "c.gif", "image/gif", []byte("GIF89a")), 400, "unsupported_media_type")
	expectErr(t, coverRawPut(t, w.path(), w.owner, "image/png", coverPNG), 400, "validation_error")
	_, stranger := register(t, base, uniqEmail())
	expectErr(t, coverPut(t, w.path(), stranger, "c.png", "image/png", coverPNG), 404, "not_found")
}

// Concurrent uploads: every one succeeds and the cover served afterwards is exactly one of
// them, bytes and Content-Type together (never one upload's type with another's bytes).
func TestCoverConcurrentUploadsLeaveOneWholeCover(t *testing.T) {
	base := baseURL(t)
	w := coverSetup(t, base, "published")
	const n = 30
	type upload struct {
		ctype   string
		content []byte
	}
	uploads := make([]upload, n)
	for i := range uploads {
		if i%2 == 0 {
			uploads[i] = upload{"image/png", append(bytes.Clone(coverPNG), byte(i))}
		} else {
			uploads[i] = upload{"image/jpeg", append(bytes.Clone(coverJPEG), byte(i))}
		}
	}
	var wg sync.WaitGroup
	statuses := make([]int, n)
	for i, u := range uploads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			statuses[i] = coverPut(t, w.path(), w.owner, "c", "application/octet-stream", u.content).Status
		}()
	}
	wg.Wait()
	for i, s := range statuses {
		if s != 200 {
			t.Fatalf("upload %d: status %d", i, s)
		}
	}
	r := coverGet(t, w)
	for _, u := range uploads {
		if bytes.Equal(r.Body, u.content) {
			if got := r.Header.Get("Content-Type"); got != u.ctype {
				t.Fatalf("served %s bytes as %s", u.ctype, got)
			}
			return
		}
	}
	t.Fatalf("served cover (%d bytes) is none of the uploads", len(r.Body))
}
