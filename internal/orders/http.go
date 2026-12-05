package orders

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// Register mounts the order routes (pieces 4 and 5).
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service) {}
