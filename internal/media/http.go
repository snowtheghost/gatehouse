package media

import (
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// maxBody caps the whole upload request: the file plus room for the multipart framing.
// The file itself is counted exactly (MaxBytes) in readFile and Detect.
const maxBody = MaxBytes + 64<<10

// Register mounts the cover routes.
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service) {
	mux.Handle("PUT /api/orgs/{orgId}/events/{eventId}/cover", httpx.Org(p, httpx.OwnerOrStaff,
		func(c *httpx.Ctx) (events.Event, error) {
			return svc.Event(c.Context(), c.OrgID, c.Caller.UserID, c.Role, c.PathValue("eventId"))
		},
		func(c *httpx.Ctx, e events.Event) error {
			data, err := readFile(c)
			if err != nil {
				return err
			}
			url, err := svc.SetCover(c.Context(), c.OrgID, e.ID, data)
			if err != nil {
				return err
			}
			return c.JSON(http.StatusOK, map[string]string{"cover_url": url})
		}))

	mux.Handle("GET /api/events/{eventId}/cover", p.Public(func(c *httpx.Ctx) error {
		cv, err := svc.PublishedCover(c.Context(), c.PathValue("eventId"))
		if err != nil {
			return err
		}
		c.W.Header().Set("Content-Type", cv.MIME) // X-Content-Type-Options: nosniff is set for every response
		c.W.Header().Set("Content-Length", strconv.Itoa(len(cv.Data)))
		c.W.WriteHeader(http.StatusOK)
		_, _ = c.W.Write(cv.Data)
		return nil
	}))
}

// readFile returns the first `file` part of a multipart/form-data body, read up to
// MaxBytes+1 bytes so Detect can tell an oversized file (413) without reading all of it.
// The part's declared type and filename are ignored: Detect judges the bytes.
func readFile(c *httpx.Ctx) ([]byte, error) {
	const want = "body must be multipart/form-data with a file field"
	mt, params, err := mime.ParseMediaType(c.R.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/form-data" {
		return nil, apperr.Invalid(want) // the spec defines the body as multipart with a file field (D7); nothing else is a file
	}
	body := http.MaxBytesReader(c.W, c.R.Body, maxBody)
	if params["boundary"] == "" {
		return nil, apperr.Invalid(want)
	}
	mr := multipart.NewReader(body, params["boundary"])
	for {
		part, err := mr.NextPart()
		if err != nil {
			return nil, bodyErr(err, want)
		}
		if part.FormName() == "file" {
			return readCapped(part)
		}
	}
}

func readCapped(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return nil, bodyErr(err, "file is malformed")
	}
	return data, nil
}

func bodyErr(err error, msg string) error {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return apperr.New(apperr.PayloadTooLarge, "request body too large")
	}
	return apperr.Invalid("%s", msg)
}
