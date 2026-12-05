// Package health serves GET /api/health: 200 {"status":"ok"} once the database is
// migrated (the server only starts listening after migrations) and answers a ping.
package health

import (
	"context"
	"net/http"
	"time"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// Pinger is satisfied by *pgxpool.Pool.
type Pinger interface {
	Ping(ctx context.Context) error
}

func Register(mux *http.ServeMux, p *httpx.Pipeline, db Pinger) {
	mux.Handle("GET /api/health", p.Public(func(c *httpx.Ctx) error {
		ctx, cancel := context.WithTimeout(c.Context(), 2*time.Second)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			httpx.WriteErrorCode(c.W, http.StatusServiceUnavailable, "unavailable", "database not reachable")
			return nil
		}
		return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
	}))
}
