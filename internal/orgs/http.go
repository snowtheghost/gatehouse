package orgs

import (
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

type handlers struct{ svc *Service }

// Register mounts the org and member routes.
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service) {
	h := handlers{svc: svc}
	mux.Handle("POST /api/orgs", p.Authed(h.create))
	mux.Handle("GET /api/orgs", p.Authed(h.listMine))
	mux.Handle("GET /api/orgs/{orgId}", httpx.Org(p, httpx.OwnerOrStaff, httpx.NoLoad, h.get))
	mux.Handle("GET /api/orgs/{orgId}/members", httpx.Org(p, httpx.OwnerOrStaff, httpx.NoLoad, h.members))
	mux.Handle("POST /api/orgs/{orgId}/members", httpx.Org(p, httpx.OwnerOnly, httpx.NoLoad, h.addMember))
	mux.Handle("PATCH /api/orgs/{orgId}/members/{userId}", httpx.Org(p, httpx.OwnerOnly, h.loadMember, h.changeRole))
	mux.Handle("DELETE /api/orgs/{orgId}/members/{userId}", httpx.Org(p, httpx.OwnerOnly, h.loadMember, h.remove))
}

func (h handlers) create(c *httpx.Ctx) error {
	var b struct {
		Name string `json:"name"`
		Slug string `json:"slug"`
	}
	if err := c.Decode(&b); err != nil {
		return err
	}
	o, err := h.svc.Create(c.Context(), c.Caller.UserID, b.Name, b.Slug)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, map[string]Org{"org": o})
}

func (h handlers) listMine(c *httpx.Ctx) error {
	req, err := c.PageParams()
	if err != nil {
		return err
	}
	rows, err := h.svc.OrgsOf(c.Context(), c.Caller.UserID, req.After, req.Fetch())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpx.NewPage(c, req, rows, func(o MyOrg) int64 { return o.Seq }))
}

func (h handlers) get(c *httpx.Ctx, _ struct{}) error {
	o, err := h.svc.Org(c.Context(), c.OrgID)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]Org{"org": o})
}

func (h handlers) members(c *httpx.Ctx, _ struct{}) error {
	req, err := c.PageParams()
	if err != nil {
		return err
	}
	rows, err := h.svc.Members(c.Context(), c.OrgID, req.After, req.Fetch())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpx.NewPage(c, req, rows, func(m Member) int64 { return m.Seq }))
}

func (h handlers) addMember(c *httpx.Ctx, _ struct{}) error {
	var b struct {
		Email string `json:"email"`
		Role  any    `json:"role"` // any JSON type: a wrong role is checked after the email lookup (D8)
	}
	if err := c.Decode(&b); err != nil {
		return err
	}
	role, _ := b.Role.(string) // a non-string role becomes "", which AddMember rejects with 400
	m, err := h.svc.AddMember(c.Context(), c.OrgID, b.Email, role)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, m)
}

// loadMember is the 404 step for /members/{userId}: the user must be a member of this org.
func (h handlers) loadMember(c *httpx.Ctx) (Member, error) {
	return h.svc.Member(c.Context(), c.OrgID, c.PathValue("userId"))
}

func (h handlers) changeRole(c *httpx.Ctx, m Member) error {
	var b struct {
		Role string `json:"role"`
	}
	if err := c.Decode(&b); err != nil {
		return err
	}
	out, err := h.svc.ChangeRole(c.Context(), c.OrgID, m.User.ID, b.Role)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, out)
}

func (h handlers) remove(c *httpx.Ctx, m Member) error {
	if err := h.svc.RemoveMember(c.Context(), c.OrgID, m.User.ID); err != nil {
		return err
	}
	return c.NoContent()
}
