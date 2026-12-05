package events

import (
	"encoding/json"
	"net/http"

	"github.com/snowtheghost/gatehouse/internal/platform/httpx"
)

// Register mounts the event and ticket-type routes (piece 3). POST .../cancel is piece 8.
func Register(mux *http.ServeMux, p *httpx.Pipeline, svc *Service) {
	h := handlers{svc}
	staff := httpx.OwnerOrStaff // every member is owner or staff
	mux.Handle("POST /api/orgs/{orgId}/events", httpx.Org(p, staff, httpx.NoLoad, h.create))
	mux.Handle("GET /api/orgs/{orgId}/events", httpx.Org(p, staff, httpx.NoLoad, h.list))
	mux.Handle("GET /api/orgs/{orgId}/events/{eventId}", httpx.Org(p, staff, h.loadEvent, h.detail))
	mux.Handle("PATCH /api/orgs/{orgId}/events/{eventId}", httpx.Org(p, staff, h.loadEvent, h.patch))
	mux.Handle("POST /api/orgs/{orgId}/events/{eventId}/publish", httpx.Org(p, staff, h.loadEvent, h.publish))
	mux.Handle("POST /api/orgs/{orgId}/events/{eventId}/ticket-types", httpx.Org(p, staff, h.loadEvent, h.addTicketType))
	mux.Handle("PATCH /api/orgs/{orgId}/events/{eventId}/ticket-types/{ttId}", httpx.Org(p, staff, h.loadTicketType, h.patchTicketType))
	mux.Handle("GET /api/events", p.Public(h.publicList))
	mux.Handle("GET /api/events/{eventId}", p.Public(h.publicDetail))
	mux.Handle("GET /api/events/{eventId}/ticket-types/{ttId}/seats", p.Public(h.seatMap))
}

type handlers struct{ svc *Service }

// UnmarshalJSON records that the field was sent, and whether it was null.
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

// loadEvent is the load step for {eventId}: 404 unless the event is this org's and the
// caller covers it (EventForCaller, Addendum A rule 8).
func (h handlers) loadEvent(c *httpx.Ctx) (Event, error) {
	return h.svc.EventForCaller(c.Context(), c.OrgID, c.Caller.UserID, c.Role, c.PathValue("eventId"))
}

func (h handlers) loadTicketType(c *httpx.Ctx) (TicketType, error) {
	e, err := h.loadEvent(c)
	if err != nil {
		return TicketType{}, err
	}
	return h.svc.TicketType(c.Context(), e.ID, c.PathValue("ttId"))
}

func (h handlers) create(c *httpx.Ctx, _ struct{}) error {
	var f EventFields
	if err := c.Decode(&f); err != nil {
		return err
	}
	e, err := h.svc.Create(c.Context(), c.OrgID, c.Caller.UserID, c.Role, f)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, map[string]any{"event": e})
}

func (h handlers) list(c *httpx.Ctx, _ struct{}) error {
	req, err := c.PageParams()
	if err != nil {
		return err
	}
	items, err := h.svc.OrgEvents(c.Context(), c.OrgID, c.Caller.UserID, c.Role, req.After, req.Fetch())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpx.NewPage(c, req, items, itemSeq))
}

func (h handlers) detail(c *httpx.Ctx, e Event) error {
	d, err := h.svc.Detail(c.Context(), e)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, d)
}

func (h handlers) patch(c *httpx.Ctx, e Event) error {
	var f EventFields
	if err := c.Decode(&f); err != nil {
		return err
	}
	e, err := h.svc.Patch(c.Context(), c.OrgID, c.Caller.UserID, c.Role, e.ID, f)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"event": e})
}

func (h handlers) publish(c *httpx.Ctx, e Event) error {
	e, err := h.svc.Publish(c.Context(), c.OrgID, e.ID)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"event": e})
}

func (h handlers) addTicketType(c *httpx.Ctx, e Event) error {
	var f TicketTypeFields
	if err := c.Decode(&f); err != nil {
		return err
	}
	t, err := h.svc.AddTicketType(c.Context(), c.OrgID, e.ID, f)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, map[string]any{"ticket_type": t})
}

func (h handlers) patchTicketType(c *httpx.Ctx, t TicketType) error {
	var f TicketTypeFields
	if err := c.Decode(&f); err != nil {
		return err
	}
	t, err := h.svc.PatchTicketType(c.Context(), c.OrgID, t.EventID, t.ID, f)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"ticket_type": t})
}

func (h handlers) publicList(c *httpx.Ctx) error {
	req, err := c.PageParams()
	if err != nil {
		return err
	}
	var slug *string
	if q := c.R.URL.Query(); q.Has("org") {
		s := q.Get("org")
		slug = &s
	}
	items, err := h.svc.PublishedEvents(c.Context(), slug, req.After, req.Fetch())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpx.NewPage(c, req, items, itemSeq))
}

func (h handlers) publicDetail(c *httpx.Ctx) error {
	d, err := h.svc.PublishedDetail(c.Context(), c.PathValue("eventId"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, d)
}

// seatMap is the public seat map (Addendum B): 404 unless the event is published and the
// ticket type is its own, then 400 for the page parameters.
func (h handlers) seatMap(c *httpx.Ctx) error {
	tt, err := h.svc.SeatTicketType(c.Context(), c.PathValue("eventId"), c.PathValue("ttId"))
	if err != nil {
		return err
	}
	req, err := c.PageParams()
	if err != nil {
		return err
	}
	seats, err := h.svc.Seats(c.Context(), tt, req.After, req.Fetch())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, httpx.NewPage(c, req, seats, seatSeq))
}

func itemSeq(i ListItem) int64 { return i.Seq }
func seatSeq(s Seat) int64     { return s.Seq }
