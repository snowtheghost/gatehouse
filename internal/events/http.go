package events

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// Register mounts the event and ticket-type routes (piece 3).
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service) {}
