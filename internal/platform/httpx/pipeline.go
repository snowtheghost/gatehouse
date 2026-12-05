package httpx

import (
	"context"
	"net/http"
	"strings"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

// Role is a member's role in an org.
type Role string

const (
	Owner Role = "owner"
	Staff Role = "staff"
)

// Role sets for Org routes.
var (
	OwnerOnly    = []Role{Owner}
	OwnerOrStaff = []Role{Owner, Staff}
)

// Caller is the authenticated user making the request.
type Caller struct {
	UserID    string
	Email     string
	TokenHash []byte // sha256 of the bearer token (logout revokes it)
}

// Authenticator resolves a bearer token to a Caller (identity implements it).
// It returns an *apperr.Error with code unauthenticated for a missing, invalid,
// expired or revoked token.
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (Caller, error)
}

// MembershipFinder returns the caller's role in an org (orgs implements it).
// It returns an *apperr.Error with code not_found when the org doesn't exist or the
// user isn't a member: the two cases must be indistinguishable (T2).
type MembershipFinder interface {
	MemberRole(ctx context.Context, orgID, userID string) (Role, error)
}

// Ctx is what a handler receives.
type Ctx struct {
	W      http.ResponseWriter
	R      *http.Request
	Caller Caller // zero for Public routes
	OrgID  string // set for Org routes
	Role   Role   // the caller's role in OrgID, set for Org routes
	p      *Pipeline
}

func (c *Ctx) Context() context.Context           { return c.R.Context() }
func (c *Ctx) PathValue(name string) string       { return c.R.PathValue(name) }
func (c *Ctx) JSON(status int, v any) error       { WriteJSON(c.W, status, v); return nil }
func (c *Ctx) NoContent() error                   { c.W.WriteHeader(http.StatusNoContent); return nil }
func (c *Ctx) Decode(dst any) error               { return DecodeJSON(c.W, c.R, dst, DefaultMaxBody) }
func (c *Ctx) DecodeMax(dst any, max int64) error { return DecodeJSON(c.W, c.R, dst, max) }

// Pipeline wraps handlers so the spec's error order is applied the same way on every
// route: 401 (authenticate), 404 (org + membership, then path objects), 403 (role),
// then the handler, which decodes the body (400) and calls the service (409).
type Pipeline struct {
	auth    Authenticator
	members MembershipFinder
	cursors *Cursors
}

func NewPipeline(auth Authenticator, members MembershipFinder, cursors *Cursors) *Pipeline {
	return &Pipeline{auth: auth, members: members, cursors: cursors}
}

// Public wraps a route that needs no authentication.
func (p *Pipeline) Public(h func(*Ctx) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := &Ctx{W: w, R: r, p: p}
		if err := h(c); err != nil {
			WriteError(w, r, err)
		}
	})
}

// Authed wraps a route that needs a valid token (401 otherwise) but has no org in its
// path. The handler must keep the order itself: load the object through its scoped
// loader (404), check the action (403), decode the body (400), call the service (409).
func (p *Pipeline) Authed(h func(*Ctx) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := &Ctx{W: w, R: r, p: p}
		if err := p.authenticate(c); err != nil {
			WriteError(w, r, err)
			return
		}
		if err := h(c); err != nil {
			WriteError(w, r, err)
		}
	})
}

// Org wraps a route under /api/orgs/{orgId}/... It runs, in this order:
//  1. 401 unless the bearer token is valid;
//  2. 404 unless {orgId} exists and the caller is a member (same answer for both);
//  3. load(c): fetch the path objects through their scoped loaders (404 if they are not
//     in this org); pass NoLoad when the route has none;
//  4. 403 unless the caller's role is in roles;
//  5. h(c, loaded): decode the body (400), then call the service (409).
//
// Never decode the body in load.
func Org[T any](p *Pipeline, roles []Role, load func(*Ctx) (T, error), h func(*Ctx, T) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := &Ctx{W: w, R: r, p: p}
		if err := p.authenticate(c); err != nil {
			WriteError(w, r, err)
			return
		}
		c.OrgID = r.PathValue("orgId")
		role, err := p.members.MemberRole(r.Context(), c.OrgID, c.Caller.UserID)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		c.Role = role
		loaded, err := load(c)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		if !hasRole(roles, role) {
			WriteError(w, r, apperr.ForbiddenErr())
			return
		}
		if err := h(c, loaded); err != nil {
			WriteError(w, r, err)
		}
	})
}

// NoLoad is the load step for Org routes with no path objects besides the org.
func NoLoad(*Ctx) (struct{}, error) { return struct{}{}, nil }

func hasRole(roles []Role, r Role) bool {
	for _, x := range roles {
		if x == r {
			return true
		}
	}
	return false
}

func (p *Pipeline) authenticate(c *Ctx) error {
	h := c.R.Header.Get("Authorization")
	scheme, token, ok := strings.Cut(h, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" || len(token) > 512 {
		return apperr.UnauthenticatedErr()
	}
	caller, err := p.auth.Authenticate(c.Context(), token)
	if err != nil {
		return err
	}
	c.Caller = caller
	return nil
}
