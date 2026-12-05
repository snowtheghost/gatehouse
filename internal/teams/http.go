package teams

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

type handlers struct{ svc *Service }

// Register mounts the seven team routes. Every one runs through httpx.Org (401, then 404
// for the org and the {teamId} loader, then the role); the handler decodes the body (400)
// and calls the service, which applies the team rules (404 for body ids, 403, 400, 409).
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service) {
	h := handlers{svc: svc}
	mux.Handle("POST /api/orgs/{orgId}/teams", httpx.Org(p, httpx.OwnerOrStaff, httpx.NoLoad, withTeamCodes(h.create)))
	mux.Handle("GET /api/orgs/{orgId}/teams", httpx.Org(p, httpx.OwnerOrStaff, httpx.NoLoad, h.list))
	mux.Handle("PATCH /api/orgs/{orgId}/teams/{teamId}", httpx.Org(p, httpx.OwnerOnly, h.loadTeam, withTeamCodes(h.update)))
	mux.Handle("DELETE /api/orgs/{orgId}/teams/{teamId}", httpx.Org(p, httpx.OwnerOnly, h.loadTeam, withTeamCodes(h.delete)))
	mux.Handle("GET /api/orgs/{orgId}/teams/{teamId}/members", httpx.Org(p, httpx.OwnerOrStaff, h.loadTeam, h.members))
	mux.Handle("POST /api/orgs/{orgId}/teams/{teamId}/members", httpx.Org(p, httpx.OwnerOrStaff, h.loadTeam, h.addMember))
	mux.Handle("DELETE /api/orgs/{orgId}/teams/{teamId}/members/{userId}", httpx.Org(p, httpx.OwnerOrStaff, h.loadTeam, h.removeMember))
}

// teamStatus is the HTTP status of the error codes Addendum A adds. httpx.WriteError knows
// only the base spec's codes (it would answer an unknown one with 500), so the routes that
// can return these write them through the shared httpx.WriteErrorCode: same error body.
var teamStatus = map[string]int{CodeTooDeep: http.StatusBadRequest, CodeCycle: http.StatusBadRequest, CodeNotEmpty: http.StatusConflict}

func withTeamCodes[T any](h func(*httpx.Ctx, T) error) func(*httpx.Ctx, T) error {
	return func(c *httpx.Ctx, v T) error {
		err := h(c, v)
		var ae *apperr.Error
		if errors.As(err, &ae) {
			if status, ok := teamStatus[ae.Code]; ok {
				httpx.WriteErrorCode(c.W, status, ae.Code, ae.Message)
				return nil
			}
		}
		return err
	}
}

// loadTeam is the 404 step for {teamId}: a team of this org, else 404.
func (h handlers) loadTeam(c *httpx.Ctx) (Team, error) {
	return h.svc.Team(c.Context(), c.OrgID, c.PathValue("teamId"))
}

func (h handlers) create(c *httpx.Ctx, _ struct{}) error {
	var b struct {
		Name         string  `json:"name"`
		ParentTeamID *string `json:"parent_team_id"` // absent or null: a root team
	}
	if err := c.Decode(&b); err != nil {
		return err
	}
	t, err := h.svc.Create(c.Context(), c.OrgID, c.Caller.UserID, c.Role, b.Name, b.ParentTeamID)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, map[string]Team{"team": t})
}

func (h handlers) list(c *httpx.Ctx, _ struct{}) error {
	req, err := c.PageParams()
	if err != nil {
		return err
	}
	rows, err := h.svc.Teams(c.Context(), c.OrgID, req.After, req.Fetch())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpx.NewPage(c, req, rows, func(t Team) int64 { return t.Seq }))
}

// UnmarshalJSON records that the key was sent; null leaves Value nil.
func (o *Opt[T]) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		o.Value = nil
		return nil
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	o.Value = &v
	return nil
}

func (h handlers) update(c *httpx.Ctx, t Team) error {
	var b struct {
		Name         Opt[string] `json:"name"`
		ParentTeamID Opt[string] `json:"parent_team_id"` // absent: unchanged; null: becomes a root
	}
	if err := c.Decode(&b); err != nil {
		return err
	}
	out, err := h.svc.Update(c.Context(), c.OrgID, t.ID, Patch{Name: b.Name, ParentTeamID: b.ParentTeamID})
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]Team{"team": out})
}

func (h handlers) delete(c *httpx.Ctx, t Team) error {
	if err := h.svc.Delete(c.Context(), c.OrgID, t.ID); err != nil {
		return err
	}
	return c.NoContent()
}

func (h handlers) members(c *httpx.Ctx, t Team) error {
	req, err := c.PageParams()
	if err != nil {
		return err
	}
	rows, err := h.svc.Members(c.Context(), c.OrgID, t.ID, req.After, req.Fetch())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpx.NewPage(c, req, rows, func(m Member) int64 { return m.Seq }))
}

func (h handlers) addMember(c *httpx.Ctx, t Team) error {
	var b struct {
		UserID string `json:"user_id"`
		Role   any    `json:"role"` // any JSON type: a bad role is 400 after the 404 and 403 checks (D8, D12)
	}
	if err := c.Decode(&b); err != nil {
		return err
	}
	role, _ := b.Role.(string) // a non-string role becomes "", which AddMember rejects with 400
	out, err := h.svc.AddMember(c.Context(), c.OrgID, c.Caller.UserID, c.Role, t.ID, b.UserID, role)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, out)
}

func (h handlers) removeMember(c *httpx.Ctx, t Team) error {
	if err := h.svc.RemoveMember(c.Context(), c.OrgID, c.Caller.UserID, c.Role, t.ID, c.PathValue("userId")); err != nil {
		return err
	}
	return c.NoContent()
}
