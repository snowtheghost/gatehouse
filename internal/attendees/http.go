package attendees

import (
	"encoding/csv"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// maxImportBody caps the whole upload: the file plus room for the multipart framing. It
// replaces the 1 MB JSON cap on this route only.
const maxImportBody = MaxFileBytes + 64<<10

// Register mounts the CSV import and export routes (owner and staff).
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service) {
	load := func(c *httpx.Ctx) (events.Event, error) {
		return svc.Event(c.Context(), c.OrgID, c.Caller.UserID, c.Role, c.PathValue("eventId"))
	}
	mux.Handle("POST /api/orgs/{orgId}/events/{eventId}/attendees/import", httpx.Org(p, httpx.OwnerOrStaff, load,
		func(c *httpx.Ctx, e events.Event) error {
			file, err := readFile(c)
			if err != nil {
				return err
			}
			res, err := svc.Import(c.Context(), c.OrgID, e.ID, file)
			if err != nil {
				return err
			}
			return c.JSON(http.StatusOK, res)
		}))
	mux.Handle("GET /api/orgs/{orgId}/events/{eventId}/attendees.csv", httpx.Org(p, httpx.OwnerOrStaff, load,
		func(c *httpx.Ctx, e events.Event) error {
			list, err := svc.Export(c.Context(), c.OrgID, e.ID)
			if err != nil {
				return err
			}
			c.W.Header().Set("Content-Type", "text/csv; charset=utf-8")
			c.W.Header().Set("Content-Disposition", `attachment; filename="attendees-`+e.ID+`.csv"`)
			w := csv.NewWriter(c.W)
			_ = w.Write(ExportHeader)
			for _, a := range list {
				_ = w.Write(a.Record())
			}
			w.Flush()
			return nil // a write error means the client went away; the status is already sent
		}))
}

// readFile returns the content of the multipart field "file", reading at most
// MaxFileBytes+1 of it (413 beyond) and maxImportBody of the request (413 beyond).
// Anything that isn't multipart/form-data with a file field is 400.
func readFile(c *httpx.Ctx) ([]byte, error) {
	mt, params, err := mime.ParseMediaType(c.R.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/form-data" || params["boundary"] == "" {
		return nil, apperr.Invalid("the request must be multipart/form-data with a file field")
	}
	mr := multipart.NewReader(http.MaxBytesReader(c.W, c.R.Body, maxImportBody), params["boundary"])
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return nil, apperr.Invalid("the file field is required")
		}
		if err != nil {
			return nil, uploadErr(err)
		}
		if part.FormName() != "file" {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(part, MaxFileBytes+1))
		if err != nil {
			return nil, uploadErr(err)
		}
		if len(data) > MaxFileBytes {
			return nil, tooLarge("the file is over %d bytes", MaxFileBytes)
		}
		return data, nil
	}
}

func uploadErr(err error) error {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return tooLarge("the upload is over %d bytes", maxImportBody)
	}
	return apperr.Invalid("the multipart body is malformed")
}
