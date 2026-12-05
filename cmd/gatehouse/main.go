// Command gatehouse is the Gatehouse API. It wires config, the pool, migrations, every
// domain's routes and (from later pieces) the background workers. No logic lives here.
//
// "gatehouse healthcheck" checks a running server and exits 0 if it is healthy (used by
// the compose healthcheck, so the image needs no curl).
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // IANA zones in any image

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/attendees"
	"github.com/snowtheghost/gatehouse/internal/checkin"
	"github.com/snowtheghost/gatehouse/internal/events"
	"github.com/snowtheghost/gatehouse/internal/identity"
	"github.com/snowtheghost/gatehouse/internal/media"
	"github.com/snowtheghost/gatehouse/internal/orders"
	"github.com/snowtheghost/gatehouse/internal/orgs"
	"github.com/snowtheghost/gatehouse/internal/payments"
	"github.com/snowtheghost/gatehouse/internal/platform/config"
	"github.com/snowtheghost/gatehouse/internal/platform/db"
	"github.com/snowtheghost/gatehouse/internal/platform/health"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
	"github.com/snowtheghost/gatehouse/internal/promos"
	"github.com/snowtheghost/gatehouse/internal/teams"
	"github.com/snowtheghost/gatehouse/internal/waitlist"
	"github.com/snowtheghost/gatehouse/internal/webhooks"
)

// webhookWorkers is how many webhook deliveries run at once.
const webhookWorkers = 4

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))
	if err := run(); err != nil {
		slog.Error("fatal", "err", err.Error())
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := connect(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}
	cursorSecret, err := db.Secret(ctx, pool, "cursor_hmac")
	if err != nil {
		return err
	}

	// Services.
	identitySvc := identity.NewService(pool, identity.PG{})
	orgsSvc := orgs.NewService(pool, orgs.PG{}, identitySvc)
	teamsSvc := teams.NewService(pool, teams.PG{})
	eventsSvc := events.NewService(pool, events.PG{}).WithTeams(teamsSvc) // org routes see events through the team scope
	ordersSvc := orders.NewService(pool, orders.PG{}, cfg.OrderHold)
	promosSvc := promos.NewService(pool, promos.PG{}, eventsSvc)
	webhooksSvc := webhooks.NewService(pool, webhooks.PG{}).WithDelivery(cfg.WebhookAllowHosts, cfg.WebhookRetryBase).WithTeams(teamsSvc)
	waitlistSvc := waitlist.NewService(pool, waitlist.PG{}, eventsSvc, ordersSvc, webhooksSvc)
	mediaSvc := media.NewService(pool, media.PG{}, eventsSvc)
	checkinSvc := checkin.NewService(pool, checkin.PG{}, eventsSvc, webhooksSvc)
	attendeesSvc := attendees.NewService(pool, attendees.PG{}, eventsSvc)
	paymentsSvc := payments.NewService(pool, payments.PG{}, ordersSvc, webhooksSvc)
	ordersSvc.Wire(eventsSvc, webhooksSvc, waitlistSvc, teamsSvc)
	ordersSvc.WithPromos(promosSvc)
	refundsSvc := payments.NewRefunds(pool, payments.RefundPG{}, paymentsSvc, ordersSvc, eventsSvc, waitlistSvc, webhooksSvc, teamsSvc)
	cancelSvc := events.NewCancels(pool, events.CancelPG{}, eventsSvc, refundsSvc, waitlistSvc, webhooksSvc).WithPromos(promosSvc)

	// Routes.
	p := httpx.NewPipeline(identity.Authenticator{Svc: identitySvc}, orgsSvc, httpx.NewCursors(cursorSecret))
	mux := http.NewServeMux()
	health.Register(mux, p, pool)
	identity.Register(mux, p, identitySvc, pool)
	orgs.Register(mux, p, orgsSvc)
	teams.Register(mux, p, teamsSvc)
	events.Register(mux, p, eventsSvc)
	events.RegisterCancel(mux, p, cancelSvc)
	orders.Register(mux, p, ordersSvc)
	promos.Register(mux, p, promosSvc, eventsSvc)
	payments.Register(mux, p, paymentsSvc)
	payments.RegisterRefunds(mux, p, refundsSvc)
	waitlist.Register(mux, p, waitlistSvc)
	checkin.Register(mux, p, checkinSvc)
	attendees.Register(mux, p, attendeesSvc)
	media.Register(mux, p, mediaSvc)
	webhooks.Register(mux, p, webhooksSvc)
	mux.Handle("/", httpx.NotFoundHandler())

	// Workers (order expiry, webhook delivery) start here in later pieces.
	workCtx, stopWork := context.WithCancel(ctx)
	waitWebhooks := webhooksSvc.Run(workCtx, webhookWorkers)
	expiryDone := make(chan struct{})
	go func() { // each second: pending orders past expires_at expire, units released (waitlist first)
		defer close(expiryDone)
		ordersSvc.RunExpiry(workCtx, time.Second)
	}()
	defer func() { stopWork(); waitWebhooks(); <-expiryDone }() // before pool.Close: in-flight deliveries finish and are recorded

	srv := newServer(cfg.Addr, httpx.Wrap(mux))
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("listening", "addr", cfg.Addr)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// newServer is the HTTP server: timeouts and the header cap. The cap is Go's default
// (1 MiB), far above the pipeline's own 512-byte token check, so oversized headers reach
// our handlers and get the spec's JSON error body. Over the cap net/http itself answers a
// plain-text 431 before our code runs (a 100 KB Authorization header did at 64 KiB).
func newServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    http.DefaultMaxHeaderBytes,
	}
}

// connect retries for up to 60 s while the database starts.
func connect(ctx context.Context, cfg config.Config) (*pgxpool.Pool, error) {
	deadline := time.Now().Add(60 * time.Second)
	for {
		pool, err := db.Open(ctx, cfg.DatabaseURL, cfg.DBMaxConns)
		if err == nil {
			if err = pool.Ping(ctx); err == nil {
				return pool, nil
			}
			pool.Close()
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		slog.Info("waiting for database")
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func healthcheck() int {
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://127.0.0.1:8080/api/health")
	if err != nil {
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
