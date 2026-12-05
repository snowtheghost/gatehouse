// Package checkin is check-in at the door (piece 9).
package checkin

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// Register mounts this domain's routes.
func Register(mux *http.ServeMux, p *httpx.Pipeline) {}
