package webhooks

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// Register mounts the webhook routes (piece 12).
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service) {}
