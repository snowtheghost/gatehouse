package waitlist

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// Register mounts the waitlist routes (piece 7).
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service) {}
