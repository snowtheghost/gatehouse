// Package payments is payments and the ledger: pay an order with the mock card, refunds, the ledger with its summary (pieces 5 and 6).
package payments

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// Register mounts this domain's routes.
func Register(mux *http.ServeMux, p *httpx.Pipeline) {}
