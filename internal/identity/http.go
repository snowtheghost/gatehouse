package identity

import (
	"context"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// Authenticator adapts the service to httpx.Authenticator for the pipeline.
type Authenticator struct{ Svc *Service }

func (a Authenticator) Authenticate(ctx context.Context, token string) (httpx.Caller, error) {
	u, th, err := a.Svc.Authenticate(ctx, token)
	if err != nil {
		return httpx.Caller{}, err
	}
	return httpx.Caller{UserID: u.ID, Email: u.Email, TokenHash: th}, nil
}

type handlers struct {
	svc  *Service
	pool *pgxpool.Pool
}

// Register mounts the auth routes.
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service, pool *pgxpool.Pool) {
	h := handlers{svc: svc, pool: pool}
	mux.Handle("POST /api/auth/register", p.Public(h.register))
	mux.Handle("POST /api/auth/login", p.Public(h.login))
	mux.Handle("POST /api/auth/logout", p.Authed(h.logout))
	mux.Handle("GET /api/me", p.Authed(h.me))
}

type userToken struct {
	User  User   `json:"user"`
	Token string `json:"token"`
}

func (h handlers) register(c *httpx.Ctx) error {
	var b struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Name     string `json:"name"`
	}
	if err := c.Decode(&b); err != nil {
		return err
	}
	u, token, err := h.svc.Register(c.Context(), b.Email, b.Password, b.Name)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, userToken{u, token})
}

func (h handlers) login(c *httpx.Ctx) error {
	var b struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := c.Decode(&b); err != nil {
		return err
	}
	u, token, err := h.svc.Login(c.Context(), b.Email, b.Password)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, userToken{u, token})
}

func (h handlers) logout(c *httpx.Ctx) error {
	if err := h.svc.Logout(c.Context(), c.Caller.TokenHash); err != nil {
		return err
	}
	return c.NoContent()
}

func (h handlers) me(c *httpx.Ctx) error {
	u, err := h.svc.UserByID(c.Context(), h.pool, c.Caller.UserID)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]User{"user": u})
}
