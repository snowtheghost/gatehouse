// Package attendees is the attendee list with ?q= search, and CSV import and export (pieces 9 and 10).
package attendees

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// Register mounts this domain's routes.
func Register(mux *http.ServeMux, p *httpx.Pipeline) {}
