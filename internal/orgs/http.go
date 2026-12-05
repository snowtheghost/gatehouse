package orgs

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// Register mounts the org and member routes (piece 2).
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service) {}
