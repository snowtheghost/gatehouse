package e2e

// Piece B3, Addendum B section 3: reserved seats. Helpers are prefixed "st" so they never
// clash with other pieces' helpers in this package. Everything goes through the API; the
// expiry tests need a short ORDER_HOLD_SECONDS and skip otherwise.

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// stWorld is an owner, an org and a published event with one seated ticket type.
type stWorld struct {
	ordWorld
}

// stNewTT adds a ticket type with the given seats (and no quantity) to eventID.
func stNewTT(t *testing.T, base, token, orgID, eventID string, seats []string, over map[string]any) map[string]any {
	t.Helper()
	b := map[string]any{"name": "Floor", "price_cents": 2500, "seats": seats}
	for k, v := range over {
		b[k] = v
	}
	r := do(t, "POST", base+"/api/orgs/"+orgID+"/events/"+eventID+"/ticket-types", token, b)
	if r.Status != 201 {
		t.Fatalf("create seated ticket type: %d %s", r.Status, r.Body)
	}
	return r.json(t)["ticket_type"].(map[string]any)
}

// stNewWorld publishes an event with one seated ticket type (over changes its body).
func stNewWorld(t *testing.T, base string, seats []string, over map[string]any) stWorld {
	t.Helper()
	ownerID, _, tok := newUser(t, base)
	orgID := createOrg(t, base, tok)["id"].(string)
	eventID := ordNewEvent(t, base, tok, orgID, nil)
	tt := stNewTT(t, base, tok, orgID, eventID, seats, over)
	ordPublish(t, base, tok, orgID, eventID)
	return stWorld{ordWorld{base: base, ownerID: ownerID, owner: tok, orgID: orgID, eventID: eventID, ttID: tt["id"].(string)}}
}

// stSeats is the body {"items": [{ticket_type_id, seats}]}.
func stSeats(ttID string, seats ...string) map[string]any {
	return map[string]any{"items": []map[string]any{{"ticket_type_id": ttID, "seats": seats}}}
}

// stOrder places buyer's order for seats of w's ticket type.
func stOrder(t *testing.T, w stWorld, buyer string, seats ...string) resp {
	t.Helper()
	return ordPost(t, w.base, buyer, w.eventID, ordKey(), stSeats(w.ttID, seats...))
}

func (w stWorld) seatsPath() string {
	return "/api/events/" + w.eventID + "/ticket-types/" + w.ttID + "/seats"
}

// stMap reads the whole seat map (every page, limit 100) as label -> status, and the labels
// in the order the route lists them.
func stMap(t *testing.T, base, path string) (map[string]string, []string) {
	t.Helper()
	status, order := map[string]string{}, []string{}
	url := base + path + "?limit=100"
	for {
		r := do(t, "GET", url, "", nil)
		if r.Status != 200 {
			t.Fatalf("seat map: %d %s", r.Status, r.Body)
		}
		m := r.json(t)
		for _, x := range m["items"].([]any) {
			s := x.(map[string]any)
			if len(s) != 2 {
				t.Fatalf("seat %v: want exactly {label, status}", s)
			}
			label := s["label"].(string)
			status[label] = s["status"].(string)
			order = append(order, label)
		}
		next, _ := m["next_cursor"].(string)
		if next == "" {
			return status, order
		}
		url = base + path + "?limit=100&cursor=" + next
	}
}

// stExpectMap checks the status of each named seat.
func stExpectMap(t *testing.T, w stWorld, want map[string]string) {
	t.Helper()
	got, _ := stMap(t, w.base, w.seatsPath())
	for label, st := range want {
		if got[label] != st {
			t.Fatalf("seat %s is %q, want %q (map %v)", label, got[label], st, got)
		}
	}
}

// stTicketSeats returns the seat of every ticket in a list of ticket objects.
func stTicketSeats(t *testing.T, tickets []any) []string {
	t.Helper()
	var out []string
	for _, x := range tickets {
		m := x.(map[string]any)
		seat, ok := m["seat"]
		if !ok {
			t.Fatalf("ticket without a seat key: %v", m)
		}
		if seat == nil {
			out = append(out, "<null>")
			continue
		}
		out = append(out, seat.(string))
	}
	slices.Sort(out)
	return out
}

func stPay(t *testing.T, base, buyer, orderID string) []any {
	t.Helper()
	r := do(t, "POST", base+"/api/orders/"+orderID+"/pay", buyer, map[string]any{"card_number": rfCard})
	if r.Status != 200 {
		t.Fatalf("pay: %d %s", r.Status, r.Body)
	}
	return r.json(t)["tickets"].([]any)
}

// "Create it with seats: a list of 1 to 5,000 seat labels, instead of quantity. Its quantity
// is the number of seats." "Ticket type responses include seated: true or false. For seated
// types, remaining is the number of available seats." D30: no seat labels on ticket types.
func TestSeatsCreateSeatedTicketType(t *testing.T) {
	base := baseURL(t)
	w := stNewWorld(t, base, []string{"A1", "a2", "BAL-3"}, nil)
	d := ordGet(t, base, "/api/events/"+w.eventID, "")
	tt := d["ticket_types"].([]any)[0].(map[string]any)
	if tt["seated"] != true || tt["quantity"] != float64(3) || tt["remaining"] != float64(3) {
		t.Fatalf("seated ticket type: %v", tt)
	}
	if _, ok := tt["seats"]; ok {
		t.Fatalf("ticket type responses do not list seats (D30): %v", tt)
	}
	other := ordNewTT(t, base, w.owner, w.orgID, w.eventID, nil)
	for _, x := range ordGet(t, base, "/api/orgs/"+w.orgID+"/events/"+w.eventID, w.owner)["ticket_types"].([]any) {
		m := x.(map[string]any)
		if m["id"] == other && m["seated"] != false {
			t.Fatalf("unseated ticket type: seated %v", m["seated"])
		}
	}
	// "Responses use the label as it was created", in the order they were created.
	_, order := stMap(t, base, w.seatsPath())
	if fmt.Sprint(order) != "[A1 a2 BAL-3]" {
		t.Fatalf("seat map order %v", order)
	}
	// 5,000 seats is the most.
	many := make([]string, 5000)
	for i := range many {
		many[i] = fmt.Sprintf("S%d", i+1)
	}
	big := stNewTT(t, base, w.owner, w.orgID, w.eventID, many, nil)
	if big["quantity"] != float64(5000) || big["remaining"] != float64(5000) || big["seated"] != true {
		t.Fatalf("5000 seats: %v", big)
	}
}

// "Labels are 1 to 10 characters: letters, digits and hyphens ... They are unique within the
// ticket type ... ignoring case." "Sending both seats and quantity, or neither, returns 400."
// D25: "a1" and "A1" in one create list is 400.
func TestSeatsCreateValidation(t *testing.T) {
	base := baseURL(t)
	w := ordNewWorld(t, base, nil)
	path := base + "/api/orgs/" + w.orgID + "/events/" + w.eventID + "/ticket-types"
	tooMany := make([]string, 5001)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("S%d", i+1)
	}
	for name, body := range map[string]map[string]any{
		"both":          {"name": "X", "price_cents": 100, "quantity": 2, "seats": []string{"A1", "A2"}},
		"neither":       {"name": "X", "price_cents": 100},
		"empty list":    {"name": "X", "price_cents": 100, "seats": []string{}},
		"5001 seats":    {"name": "X", "price_cents": 100, "seats": tooMany},
		"11 characters": {"name": "X", "price_cents": 100, "seats": []string{"ABCDEFGHIJK"}},
		"empty label":   {"name": "X", "price_cents": 100, "seats": []string{""}},
		"space":         {"name": "X", "price_cents": 100, "seats": []string{"A 1"}},
		"underscore":    {"name": "X", "price_cents": 100, "seats": []string{"A_1"}},
		"non-ascii":     {"name": "X", "price_cents": 100, "seats": []string{"Ä1"}},
		"same twice":    {"name": "X", "price_cents": 100, "seats": []string{"A1", "B1", "A1"}},
		"same any case": {"name": "X", "price_cents": 100, "seats": []string{"a1", "A1"}},
		"not a list":    {"name": "X", "price_cents": 100, "seats": "A1"},
		"not strings":   {"name": "X", "price_cents": 100, "seats": []int{1, 2}},
	} {
		t.Run(name, func(t *testing.T) {
			expectErr(t, do(t, "POST", path, w.owner, body), 400, "validation_error")
		})
	}
	// 10 characters, letters, digits and hyphens: fine.
	stNewTT(t, base, w.owner, w.orgID, w.eventID, []string{"ABCDEFGHIJ", "z-9", "-"}, nil)
}

// "Seats can't be changed after the ticket type is created. PATCH with seats or quantity on
// a seated ticket type returns 400."
func TestSeatsPatch(t *testing.T) {
	base := baseURL(t)
	w := stNewWorld(t, base, []string{"A1", "A2"}, nil)
	path := base + "/api/orgs/" + w.orgID + "/events/" + w.eventID + "/ticket-types/"
	expectErr(t, do(t, "PATCH", path+w.ttID, w.owner, map[string]any{"seats": []string{"A1"}}), 400, "validation_error")
	expectErr(t, do(t, "PATCH", path+w.ttID, w.owner, map[string]any{"quantity": 5}), 400, "validation_error")
	expectErr(t, do(t, "PATCH", path+w.ttID, w.owner, map[string]any{"quantity": 2}), 400, "validation_error")
	r := do(t, "PATCH", path+w.ttID, w.owner, map[string]any{"name": "Stalls", "price_cents": 3000})
	if r.Status != 200 {
		t.Fatalf("PATCH name of a seated type: %d %s", r.Status, r.Body)
	}
	tt := r.json(t)["ticket_type"].(map[string]any)
	if tt["seated"] != true || tt["quantity"] != float64(2) || tt["name"] != "Stalls" {
		t.Fatalf("after PATCH: %v", tt)
	}
	plain := ordNewTT(t, base, w.owner, w.orgID, w.eventID, nil)
	expectErr(t, do(t, "PATCH", path+plain, w.owner, map[string]any{"seats": []string{"A1"}}), 400, "validation_error")
}

// "GET /api/events/{eventId}/ticket-types/{ttId}/seats  Anyone, for published events  200
// paginated list of {label, status} in the order they were created". D30: unseated is 200 [].
func TestSeatMapRoute(t *testing.T) {
	base := baseURL(t)
	w := stNewWorld(t, base, []string{"C3", "A1", "b2"}, nil)
	r := do(t, "GET", base+w.seatsPath()+"?limit=2", "", nil)
	if r.Status != 200 {
		t.Fatalf("seat map: %d %s", r.Status, r.Body)
	}
	page := r.json(t)
	items := page["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["label"] != "C3" || items[1].(map[string]any)["label"] != "A1" ||
		items[0].(map[string]any)["status"] != "available" {
		t.Fatalf("first page %v", items)
	}
	next, _ := page["next_cursor"].(string)
	if next == "" {
		t.Fatalf("no next_cursor: %s", r.Body)
	}
	r = do(t, "GET", base+w.seatsPath()+"?limit=2&cursor="+next, "", nil)
	items = r.json(t)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["label"] != "b2" || r.json(t)["next_cursor"] != nil {
		t.Fatalf("second page %s", r.Body)
	}
	expectErr(t, do(t, "GET", base+w.seatsPath()+"?limit=0", "", nil), 400, "validation_error")
	expectErr(t, do(t, "GET", base+w.seatsPath()+"?cursor=nope", "", nil), 400, "validation_error")

	// An unseated ticket type: 200 with an empty list (D30).
	plain := ordNewTT(t, base, w.owner, w.orgID, w.eventID, nil)
	r = do(t, "GET", base+"/api/events/"+w.eventID+"/ticket-types/"+plain+"/seats", "", nil)
	if r.Status != 200 || len(r.json(t)["items"].([]any)) != 0 {
		t.Fatalf("unseated seat map: %d %s", r.Status, r.Body)
	}
	// Unknown ticket type, a ticket type of another event, a draft event: 404.
	expectErr(t, do(t, "GET", base+"/api/events/"+w.eventID+"/ticket-types/tt_nope/seats", "", nil), 404, "not_found")
	draft := ordNewEvent(t, base, w.owner, w.orgID, nil)
	draftTT := stNewTT(t, base, w.owner, w.orgID, draft, []string{"A1"}, nil)["id"].(string)
	expectErr(t, do(t, "GET", base+"/api/events/"+draft+"/ticket-types/"+draftTT+"/seats", "", nil), 404, "not_found")
	expectErr(t, do(t, "GET", base+"/api/events/"+w.eventID+"/ticket-types/"+draftTT+"/seats", "", nil), 404, "not_found")
	expectErr(t, do(t, "GET", base+"/api/events/"+draft+"/ticket-types/"+w.ttID+"/seats", "", nil), 404, "not_found")
}

// "Sending quantity for a seated type, seats for an unseated one, an unknown label, or the
// same seat twice in one order returns 400 validation_error." "max_per_order counts seats."
func TestSeatOrderValidation(t *testing.T) {
	base := baseURL(t)
	w := stNewWorld(t, base, []string{"A1", "A2", "A3", "A4"}, map[string]any{"max_per_order": 3})
	plain := ordNewTT(t, base, w.owner, w.orgID, w.eventID, nil)
	_, _, buyer := newUser(t, base)
	line := func(m map[string]any) map[string]any { return map[string]any{"items": []map[string]any{m}} }
	for name, body := range map[string]map[string]any{
		"quantity on seated":       line(map[string]any{"ticket_type_id": w.ttID, "quantity": 1}),
		"both on seated":           line(map[string]any{"ticket_type_id": w.ttID, "quantity": 1, "seats": []string{"A1"}}),
		"seats on unseated":        line(map[string]any{"ticket_type_id": plain, "seats": []string{"A1"}}),
		"empty seats unseated":     line(map[string]any{"ticket_type_id": plain, "seats": []string{}}),
		"unknown label":            stSeats(w.ttID, "A1", "Z9"),
		"malformed label":          stSeats(w.ttID, "A 1"),
		"same seat twice":          stSeats(w.ttID, "A1", "A1"),
		"same seat any case":       stSeats(w.ttID, "a1", "A1"),
		"empty seats":              stSeats(w.ttID),
		"neither":                  line(map[string]any{"ticket_type_id": w.ttID}),
		"seats not a list":         line(map[string]any{"ticket_type_id": w.ttID, "seats": "A1"}),
		"twice across two lines":   {"items": []map[string]any{{"ticket_type_id": w.ttID, "seats": []string{"A1"}}, {"ticket_type_id": w.ttID, "seats": []string{"a1"}}}},
		"seats and quantity lines": {"items": []map[string]any{{"ticket_type_id": w.ttID, "seats": []string{"A1"}}, {"ticket_type_id": w.ttID, "quantity": 1}}},
	} {
		t.Run(name, func(t *testing.T) {
			expectErr(t, ordPost(t, base, buyer, w.eventID, ordKey(), body), 400, "validation_error")
		})
	}
	expectErr(t, stOrder(t, w, buyer, "A1", "A2", "A3", "A4"), 400, "max_per_order_exceeded")
	// Two lines for the same seated type add up against max_per_order too.
	expectErr(t, ordPost(t, base, buyer, w.eventID, ordKey(), map[string]any{"items": []map[string]any{
		{"ticket_type_id": w.ttID, "seats": []string{"A1", "A2"}}, {"ticket_type_id": w.ttID, "seats": []string{"A3", "A4"}}}}),
		400, "max_per_order_exceeded")
	// Nothing was held by any of them.
	stExpectMap(t, w, map[string]string{"A1": "available", "A2": "available", "A3": "available", "A4": "available"})
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 4 {
		t.Fatalf("remaining %d, want 4", n)
	}
}

// Seats held at create (case ignored, label as created), sold at pay, freed by a refund:
// "status is available, held (in a pending order) or sold." "If any requested seat isn't
// available, nothing is held and the response is 409 seat_unavailable." "Each ticket of a
// seated type has a seat label. Tickets of unseated types have seat: null."
func TestSeatHoldPayRefund(t *testing.T) {
	base := baseURL(t)
	w := stNewWorld(t, base, []string{"A1", "A2", "A3", "A4"}, nil)
	_, _, b1 := newUser(t, base)
	_, _, b2 := newUser(t, base)
	o, tickets := ordCreated(t, stOrder(t, w, b1, "a2", "A1"))
	if o["status"] != "pending" || len(tickets) != 0 || o["items"].([]any)[0].(map[string]any)["quantity"] != float64(2) {
		t.Fatalf("seat order: %v %v", o, tickets)
	}
	stExpectMap(t, w, map[string]string{"A1": "held", "A2": "held", "A3": "available", "A4": "available"})
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 2 {
		t.Fatalf("remaining %d, want 2 available seats", n)
	}
	// One taken seat among free ones: nothing held, 409.
	expectErr(t, stOrder(t, w, b2, "A3", "A2"), 409, "seat_unavailable")
	stExpectMap(t, w, map[string]string{"A3": "available", "A4": "available"})

	paid := stPay(t, base, b1, o["id"].(string))
	if got := stTicketSeats(t, paid); fmt.Sprint(got) != "[A1 A2]" {
		t.Fatalf("ticket seats %v, want the labels as created", got)
	}
	stExpectMap(t, w, map[string]string{"A1": "sold", "A2": "sold", "A3": "available"})
	expectErr(t, stOrder(t, w, b2, "A1"), 409, "seat_unavailable")
	// The seat shows on GET /api/orders/{id} and /api/me/tickets too.
	view := ordGet(t, base, "/api/orders/"+o["id"].(string), b1)
	if got := stTicketSeats(t, view["tickets"].([]any)); fmt.Sprint(got) != "[A1 A2]" {
		t.Fatalf("order view seats %v", got)
	}
	mine := ordGet(t, base, "/api/me/tickets", b1)
	if got := stTicketSeats(t, mine["items"].([]any)); fmt.Sprint(got) != "[A1 A2]" {
		t.Fatalf("/me/tickets seats %v", got)
	}

	// Refund the A1 ticket: A1 is available again, A2 stays sold.
	var a1 string
	for _, x := range view["tickets"].([]any) {
		if m := x.(map[string]any); m["seat"] == "A1" {
			a1 = m["id"].(string)
		}
	}
	r, err := rfRefund(base, w.owner, w.orgID, o["id"].(string), ordKey(), []string{a1})
	if err != nil || r.Status != 201 {
		t.Fatalf("refund: %v %d %s", err, r.Status, r.Body)
	}
	stExpectMap(t, w, map[string]string{"A1": "available", "A2": "sold", "A3": "available"})
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 3 {
		t.Fatalf("remaining %d after the refund, want 3", n)
	}
	o2, _ := ordCreated(t, stOrder(t, w, b2, "A1"))
	if o2["status"] != "pending" {
		t.Fatalf("refunded seat sells again: %v", o2)
	}

	// An unseated ticket type in the same event: seat null.
	plain := ordNewTT(t, base, w.owner, w.orgID, w.eventID, map[string]any{"price_cents": 0})
	_, free := ordCreated(t, ordPost(t, base, b2, w.eventID, ordKey(), ordItems(plain, 2)))
	if got := stTicketSeats(t, free); fmt.Sprint(got) != "[<null> <null>]" {
		t.Fatalf("unseated tickets: seat %v, want null", got)
	}
}

// A buyer's cancel frees the seats at once; a free seated order is paid with its seats sold.
func TestSeatCancelAndFreeOrder(t *testing.T) {
	base := baseURL(t)
	w := stNewWorld(t, base, []string{"R1", "R2", "R3"}, nil)
	_, _, buyer := newUser(t, base)
	o, _ := ordCreated(t, stOrder(t, w, buyer, "R1", "R2"))
	stExpectMap(t, w, map[string]string{"R1": "held", "R2": "held"})
	if r := do(t, "POST", base+"/api/orders/"+o["id"].(string)+"/cancel", buyer, nil); r.Status != 200 {
		t.Fatalf("cancel: %d %s", r.Status, r.Body)
	}
	stExpectMap(t, w, map[string]string{"R1": "available", "R2": "available", "R3": "available"})
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 3 {
		t.Fatalf("remaining %d, want 3", n)
	}

	fw := stNewWorld(t, base, []string{"F1", "F2"}, map[string]any{"price_cents": 0})
	fo, tickets := ordCreated(t, stOrder(t, fw, buyer, "f2"))
	if fo["status"] != "paid" || fmt.Sprint(stTicketSeats(t, tickets)) != "[F2]" {
		t.Fatalf("free seated order: %v %v", fo, tickets)
	}
	stExpectMap(t, fw, map[string]string{"F1": "available", "F2": "sold"})
}

// "For idempotency, the order of seats in a line doesn't make a body different." D25: nor
// does seat case.
func TestSeatIdempotency(t *testing.T) {
	base := baseURL(t)
	w := stNewWorld(t, base, []string{"A1", "A2", "A3"}, nil)
	_, _, buyer := newUser(t, base)
	key := ordKey()
	first := ordPost(t, base, buyer, w.eventID, key, stSeats(w.ttID, "A1", "A2"))
	o, _ := ordCreated(t, first)
	again := ordPost(t, base, buyer, w.eventID, key, stSeats(w.ttID, "a2", "a1"))
	if again.Status != 201 || string(again.Body) != string(first.Body) {
		t.Fatalf("replay with seats reordered and in another case: %d %s", again.Status, again.Body)
	}
	expectErr(t, ordPost(t, base, buyer, w.eventID, key, stSeats(w.ttID, "A1", "A3")), 409, "idempotency_conflict")
	expectErr(t, ordPost(t, base, buyer, w.eventID, key, stSeats(w.ttID, "A1")), 409, "idempotency_conflict")
	stExpectMap(t, w, map[string]string{"A1": "held", "A2": "held", "A3": "available"})
	if l := ordGet(t, base, "/api/me/orders", buyer)["items"].([]any); len(l) != 1 || l[0].(map[string]any)["id"] != o["id"] {
		t.Fatalf("one order only: %v", l)
	}
}

// "A seat is never held or sold twice. When orders asking for overlapping seats arrive at
// the same moment, each seat goes to at most one of them, and every request gets a normal
// response, never a 500 or a timeout." 30 buyers, 10 seats, each asks for two neighbours.
func TestSeatRace(t *testing.T) {
	base := baseURL(t)
	labels := make([]string, 10)
	for i := range labels {
		labels[i] = fmt.Sprintf("S%d", i)
	}
	w := stNewWorld(t, base, labels, nil)
	const n = 30
	buyers := make([]string, n)
	for i := range buyers {
		_, _, buyers[i] = newUser(t, base)
	}
	want := func(i int) []string { return []string{labels[i%10], labels[(i+1)%10]} }
	start := time.Now()
	rs, errs := ordParallel(n, func(i int) (resp, error) {
		return ordSend("POST", base+"/api/events/"+w.eventID+"/orders", buyers[i], ordKey(), stSeats(w.ttID, want(i)...))
	})
	if d := time.Since(start); d > 20*time.Second {
		t.Fatalf("30 seat orders took %v", d)
	}
	owner := map[string]int{}
	wins := 0
	for i, r := range rs {
		if errs[i] != nil {
			t.Fatalf("request %d: %v", i, errs[i])
		}
		switch r.Status {
		case 201:
			wins++
			for _, s := range want(i) {
				if j, taken := owner[s]; taken {
					t.Fatalf("seat %s went to orders %d and %d", s, j, i)
				}
				owner[s] = i
			}
		case 409:
			expectErr(t, r, 409, "seat_unavailable")
		default:
			t.Fatalf("request %d: %d %s", i, r.Status, r.Body)
		}
	}
	if wins == 0 || wins > 5 {
		t.Fatalf("%d orders won 2 of 10 seats each", wins)
	}
	got, _ := stMap(t, base, w.seatsPath())
	held := 0
	for label, st := range got {
		_, taken := owner[label]
		if taken != (st == "held") || (st != "held" && st != "available") {
			t.Fatalf("seat %s is %s, taken by a winner: %v", label, st, taken)
		}
		if st == "held" {
			held++
		}
	}
	if held != 2*wins || ordRemaining(t, base, w.eventID, w.ttID) != 10-held {
		t.Fatalf("%d seats held for %d winners; remaining %d", held, wins, ordRemaining(t, base, w.eventID, w.ttID))
	}
	// Asking for every seat now: some are taken, so seat_unavailable (never sold_out, even
	// when no seat is left at all).
	expectErr(t, stOrder(t, w, buyers[0], labels...), 409, "seat_unavailable")
	one := stNewWorld(t, base, []string{"ONLY"}, nil)
	ordCreated(t, stOrder(t, one, buyers[1], "ONLY"))
	expectErr(t, stOrder(t, one, buyers[2], "only"), 409, "seat_unavailable")
}

// "Waitlist: works as before. A freed seat goes to the first person in line, as a pending
// order for that seat." Here a refund frees the seat.
func TestSeatWaitlistTakesFreedSeat(t *testing.T) {
	base := baseURL(t)
	w := stNewWorld(t, base, []string{"W1", "W2"}, nil)
	_, _, b1 := newUser(t, base)
	_, _, waiter := newUser(t, base)
	_, _, public := newUser(t, base)
	o, _ := ordCreated(t, stOrder(t, w, b1, "W1", "W2"))
	tickets := stPay(t, base, b1, o["id"].(string))
	if r := do(t, "POST", base+wlPath(w.eventID, w.ttID, ""), waiter, nil); r.Status != 201 {
		t.Fatalf("join waitlist: %d %s", r.Status, r.Body)
	}
	var w2 string
	for _, x := range tickets {
		if m := x.(map[string]any); m["seat"] == "W2" {
			w2 = m["id"].(string)
		}
	}
	if r, err := rfRefund(base, w.owner, w.orgID, o["id"].(string), ordKey(), []string{w2}); err != nil || r.Status != 201 {
		t.Fatalf("refund: %v %d %s", err, r.Status, r.Body)
	}
	// The waiter now holds W2 in a pending order; the public can't buy it.
	stExpectMap(t, w, map[string]string{"W1": "sold", "W2": "held"})
	expectErr(t, stOrder(t, w, public, "W2"), 409, "seat_unavailable")
	mine := ordGet(t, base, "/api/me/orders", waiter)["items"].([]any)
	if len(mine) != 1 {
		t.Fatalf("waiter orders %v", mine)
	}
	po := mine[0].(map[string]any)
	if po["status"] != "pending" || po["items"].([]any)[0].(map[string]any)["quantity"] != float64(1) {
		t.Fatalf("promoted order %v", po)
	}
	got := stPay(t, base, waiter, po["id"].(string))
	if fmt.Sprint(stTicketSeats(t, got)) != "[W2]" {
		t.Fatalf("promoted ticket seat %v, want W2", stTicketSeats(t, got))
	}
	stExpectMap(t, w, map[string]string{"W1": "sold", "W2": "sold"})
}

// A cancel by a buyer with a waiter in line: the freed seat goes to the waiter; with two seats
// freed and one waiter, the other is available again.
func TestSeatWaitlistOnCancel(t *testing.T) {
	base := baseURL(t)
	w := stNewWorld(t, base, []string{"K1", "K2"}, nil)
	_, _, b1 := newUser(t, base)
	_, _, waiter := newUser(t, base)
	o, _ := ordCreated(t, stOrder(t, w, b1, "K1", "K2"))
	if r := do(t, "POST", base+wlPath(w.eventID, w.ttID, ""), waiter, nil); r.Status != 201 {
		t.Fatalf("join waitlist: %d %s", r.Status, r.Body)
	}
	if r := do(t, "POST", base+"/api/orders/"+o["id"].(string)+"/cancel", b1, nil); r.Status != 200 {
		t.Fatalf("cancel: %d %s", r.Status, r.Body)
	}
	got, _ := stMap(t, base, w.seatsPath())
	if (got["K1"] == "held") == (got["K2"] == "held") || (got["K1"] != "available" && got["K2"] != "available") {
		t.Fatalf("one seat to the waiter, one back on sale: %v", got)
	}
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 1 {
		t.Fatalf("remaining %d, want 1", n)
	}
	mine := ordGet(t, base, "/api/me/orders", waiter)["items"].([]any)
	if len(mine) != 1 || mine[0].(map[string]any)["status"] != "pending" {
		t.Fatalf("waiter orders %v", mine)
	}
}

// "Seats freed by a refund, expiry or cancellation are available again, unless the waitlist
// takes them first." Expiry needs a short hold (ORDER_HOLD_SECONDS).
func TestSeatExpiry(t *testing.T) {
	base := baseURL(t)
	hold := ordHoldSeconds()
	if hold > 10 {
		t.Skip("needs a short ORDER_HOLD_SECONDS")
	}
	w := stNewWorld(t, base, []string{"E1", "E2", "E3"}, nil)
	_, _, b1 := newUser(t, base)
	_, _, waiter := newUser(t, base)
	ordCreated(t, stOrder(t, w, b1, "E1"))
	ordCreated(t, stOrder(t, w, b1, "E2", "E3"))
	if r := do(t, "POST", base+wlPath(w.eventID, w.ttID, ""), waiter, nil); r.Status != 201 {
		t.Fatalf("join waitlist: %d %s", r.Status, r.Body)
	}
	stExpectMap(t, w, map[string]string{"E1": "held", "E2": "held", "E3": "held"})
	deadline := time.Now().Add(time.Duration(hold+15) * time.Second)
	for {
		got, _ := stMap(t, base, w.seatsPath())
		held := 0
		for _, st := range got {
			if st == "held" {
				held++
			}
		}
		if held == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("seats after expiry: %v", got)
		}
		time.Sleep(500 * time.Millisecond)
	}
	mine := ordGet(t, base, "/api/me/orders", waiter)["items"].([]any)
	if len(mine) != 1 || mine[0].(map[string]any)["status"] != "pending" {
		t.Fatalf("waiter orders %v", mine)
	}
	if n := ordRemaining(t, base, w.eventID, w.ttID); n != 2 {
		t.Fatalf("remaining %d, want 2", n)
	}
}

// "Check-in, attendee lists and CSV exports show each ticket's seat. The export gains a seat
// column after ticket_type."
func TestSeatCheckinAttendeesExport(t *testing.T) {
	base := baseURL(t)
	w := stNewWorld(t, base, []string{"-1", "Q2"}, map[string]any{"price_cents": 0})
	_, _, buyer := newUser(t, base)
	_, tickets := ordCreated(t, stOrder(t, w, buyer, "Q2"))
	code := tickets[0].(map[string]any)["code"].(string)
	r := do(t, "POST", base+"/api/orgs/"+w.orgID+"/events/"+w.eventID+"/check-in", w.owner, map[string]any{"code": code})
	if r.Status != 200 || r.json(t)["ticket"].(map[string]any)["seat"] != "Q2" {
		t.Fatalf("check-in: %d %s", r.Status, r.Body)
	}
	plain := ordNewTT(t, base, w.owner, w.orgID, w.eventID, map[string]any{"price_cents": 0, "name": "Standing"})
	ordCreated(t, ordPost(t, base, buyer, w.eventID, ordKey(), ordItems(plain, 1)))
	att := ordGet(t, base, "/api/orgs/"+w.orgID+"/events/"+w.eventID+"/attendees", w.owner)["items"].([]any)
	if got := stTicketSeats(t, att); fmt.Sprint(got) != "[<null> Q2]" {
		t.Fatalf("attendee seats %v", got)
	}
	r = p10Do(t, "GET", base+"/api/orgs/"+w.orgID+"/events/"+w.eventID+"/attendees.csv", w.owner, "", nil)
	if r.Status != 200 {
		t.Fatalf("export: %d %s", r.Status, r.Body)
	}
	recs, err := csv.NewReader(strings.NewReader(string(r.Body))).ReadAll()
	if err != nil || len(recs) != 3 {
		t.Fatalf("export: %v %q", err, r.Body)
	}
	if fmt.Sprint(recs[0]) != "[ticket_id email name ticket_type seat status checked_in_at]" {
		t.Fatalf("export header %q", recs[0])
	}
	if recs[1][3] != "Floor" || recs[1][4] != "Q2" || recs[1][5] != "checked_in" || recs[2][4] != "" || recs[2][3] != "Standing" {
		t.Fatalf("export rows %q", recs[1:])
	}
	// A label starting with - is defused like every other cell (T5).
	_, t2 := ordCreated(t, stOrder(t, w, buyer, "-1"))
	if t2[0].(map[string]any)["seat"] != "-1" {
		t.Fatalf("seat %v", t2[0])
	}
	r = p10Do(t, "GET", base+"/api/orgs/"+w.orgID+"/events/"+w.eventID+"/attendees.csv", w.owner, "", nil)
	recs, _ = csv.NewReader(strings.NewReader(string(r.Body))).ReadAll()
	if recs[3][4] != "'-1" {
		t.Fatalf("formula seat cell %q", recs[3][4])
	}
}

// "CSV import: rows for a seated ticket type are invalid and reported in errors."
func TestSeatCSVImportRefusesSeatedRows(t *testing.T) {
	base := baseURL(t)
	w := p10NewWorld(t, base, 10)
	seated := stNewTT(t, base, w.tok, w.orgID, w.eventID, []string{"A1", "A2"}, map[string]any{"name": "Seated"})
	res := p10Import(t, w, "email,name,ticket_type\na@example.com,Ann,General\nb@example.com,Bob,Seated\n")
	if res.Imported != 1 || len(res.Errors) != 1 || res.Errors[0].Row != 2 || res.Errors[0].Reason == "" {
		t.Fatalf("import %+v", res)
	}
	if n := ordRemaining(t, base, w.eventID, seated["id"].(string)); n != 2 {
		t.Fatalf("seated remaining %d, want 2", n)
	}
}

// Event cancel frees every seat (Release never promotes for a cancelled event): the seated
// ticket type's remaining is back to its quantity, sold and held seats included.
func TestSeatEventCancel(t *testing.T) {
	base := baseURL(t)
	w := stNewWorld(t, base, []string{"X1", "X2", "X3"}, nil)
	_, _, b1 := newUser(t, base)
	o, _ := ordCreated(t, stOrder(t, w, b1, "X1"))
	stPay(t, base, b1, o["id"].(string))
	ordCreated(t, stOrder(t, w, b1, "X2"))
	if r := do(t, "POST", base+"/api/orgs/"+w.orgID+"/events/"+w.eventID+"/cancel", w.owner, nil); r.Status != 200 {
		t.Fatalf("cancel event: %d %s", r.Status, r.Body)
	}
	for _, x := range ordGet(t, base, "/api/orgs/"+w.orgID+"/events/"+w.eventID, w.owner)["ticket_types"].([]any) {
		if m := x.(map[string]any); m["remaining"] != float64(3) {
			t.Fatalf("after event cancel: %v", m)
		}
	}
	expectErr(t, do(t, "GET", base+w.seatsPath(), "", nil), 404, "not_found")
	if out := evSQL(t, `SELECT count(*) FROM seats s JOIN ticket_types t ON t.id = s.ticket_type_id
		WHERE t.event_id = $1 AND (s.status <> 'available' OR s.order_id IS NOT NULL)`, w.eventID); out != "0" {
		t.Fatalf("%s seats still taken after the event was cancelled", out)
	}
}

// stItemSeats is each order item's seats, by ticket type id: its labels, or "<none>" when the
// item has no seats key at all (an unseated line).
func stItemSeats(t *testing.T, order map[string]any) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, x := range order["items"].([]any) {
		it := x.(map[string]any)
		seats, ok := it["seats"]
		if !ok {
			out[it["ticket_type_id"].(string)] = "<none>"
			continue
		}
		out[it["ticket_type_id"].(string)] = fmt.Sprint(seats)
	}
	return out
}

// stExpectItemSeats checks an order's items: want maps ticket type id -> fmt of its seats.
func stExpectItemSeats(t *testing.T, where string, order map[string]any, want map[string]string) {
	t.Helper()
	got := stItemSeats(t, order)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%s: item seats %v, want %v (order %v)", where, got, want, order)
	}
}

// stListed finds order id in a list of orders.
func stListed(t *testing.T, list []any, id string) map[string]any {
	t.Helper()
	for _, x := range list {
		if o := x.(map[string]any); o["id"] == id {
			return o
		}
	}
	t.Fatalf("order %s not in %v", id, list)
	return nil
}

// D37: "an order's item for a seated line carries its seats: the labels as created, in seat
// map order, on every order view". Addendum B: "A freed seat goes to the first person in
// line, as a pending order for that seat". An unseated line has no seats key. The item keeps
// its seats after the order is cancelled or refunded.
func TestSeatOrderItemNamesSeats(t *testing.T) {
	base := baseURL(t)
	w := stNewWorld(t, base, []string{"A1", "a2", "B-3", "C4"}, nil)
	plain := ordNewTT(t, base, w.owner, w.orgID, w.eventID, nil)
	_, _, buyer := newUser(t, base)
	body := map[string]any{"items": []map[string]any{
		{"ticket_type_id": w.ttID, "seats": []string{"b-3", "A2", "a1"}},
		{"ticket_type_id": plain, "quantity": 2},
	}}
	o, _ := ordCreated(t, ordPost(t, base, buyer, w.eventID, ordKey(), body))
	id := o["id"].(string)
	want := map[string]string{w.ttID: "[A1 a2 B-3]", plain: "<none>"}
	stExpectItemSeats(t, "create", o, want)
	stExpectItemSeats(t, "GET /api/orders/{id}", ordGet(t, base, "/api/orders/"+id, buyer)["order"].(map[string]any), want)
	stExpectItemSeats(t, "GET /api/orders/{id} as owner", ordGet(t, base, "/api/orders/"+id, w.owner)["order"].(map[string]any), want)
	stExpectItemSeats(t, "/api/me/orders", stListed(t, ordGet(t, base, "/api/me/orders", buyer)["items"].([]any), id), want)
	stExpectItemSeats(t, "org orders", stListed(t, ordGet(t, base, "/api/orgs/"+w.orgID+"/orders", w.owner)["items"].([]any), id), want)

	// Cancelled: the seats go back on sale, and the order still names the ones it held.
	r := do(t, "POST", base+"/api/orders/"+id+"/cancel", buyer, nil)
	if r.Status != 200 {
		t.Fatalf("cancel: %d %s", r.Status, r.Body)
	}
	stExpectItemSeats(t, "cancel", r.json(t)["order"].(map[string]any), want)
	stExpectMap(t, w, map[string]string{"A1": "available", "a2": "available", "B-3": "available"})
	stExpectItemSeats(t, "GET after cancel", ordGet(t, base, "/api/orders/"+id, buyer)["order"].(map[string]any), want)
	stExpectItemSeats(t, "/me/orders after cancel", stListed(t, ordGet(t, base, "/api/me/orders", buyer)["items"].([]any), id), want)

	// Paid, then refunded in full: pay, refund and GET all name the seats.
	o2, _ := ordCreated(t, stOrder(t, w, buyer, "c4", "A2"))
	id2 := o2["id"].(string)
	want2 := map[string]string{w.ttID: "[a2 C4]"}
	stExpectItemSeats(t, "create 2", o2, want2)
	pr := do(t, "POST", base+"/api/orders/"+id2+"/pay", buyer, map[string]any{"card_number": rfCard})
	if pr.Status != 200 {
		t.Fatalf("pay: %d %s", pr.Status, pr.Body)
	}
	pv := pr.json(t)
	stExpectItemSeats(t, "pay", pv["order"].(map[string]any), want2)
	var tids []string
	for _, x := range pv["tickets"].([]any) {
		tids = append(tids, x.(map[string]any)["id"].(string))
	}
	rr, err := rfRefund(base, w.owner, w.orgID, id2, ordKey(), tids)
	if err != nil || rr.Status != 201 {
		t.Fatalf("refund: %v %d %s", err, rr.Status, rr.Body)
	}
	stExpectItemSeats(t, "refund", rr.json(t)["order"].(map[string]any), want2)
	g := ordGet(t, base, "/api/orders/"+id2, buyer)["order"].(map[string]any)
	if g["status"] != "refunded" {
		t.Fatalf("order after full refund: %v", g)
	}
	stExpectItemSeats(t, "GET after refund", g, want2)
	stExpectMap(t, w, map[string]string{"a2": "available", "C4": "available"})

	// A free seated order (paid at create) names its seats too.
	fw := stNewWorld(t, base, []string{"Z9", "z1"}, map[string]any{"price_cents": 0})
	fo, _ := ordCreated(t, stOrder(t, fw, buyer, "Z1", "z9"))
	if fo["status"] != "paid" {
		t.Fatalf("free order %v", fo)
	}
	stExpectItemSeats(t, "free create", fo, map[string]string{fw.ttID: "[Z9 z1]"})
}

// D37 after expiry: the expired order still names the seats it held. Needs a short
// ORDER_HOLD_SECONDS.
func TestSeatOrderItemAfterExpiry(t *testing.T) {
	base := baseURL(t)
	hold := ordHoldSeconds()
	if hold > 10 {
		t.Skip("needs a short ORDER_HOLD_SECONDS")
	}
	w := stNewWorld(t, base, []string{"m2", "M1"}, nil)
	_, _, buyer := newUser(t, base)
	o, _ := ordCreated(t, stOrder(t, w, buyer, "M1", "M2"))
	id := o["id"].(string)
	want := map[string]string{w.ttID: "[m2 M1]"}
	deadline := time.Now().Add(time.Duration(hold+15) * time.Second)
	for {
		g := ordGet(t, base, "/api/orders/"+id, buyer)["order"].(map[string]any)
		if g["status"] == "expired" {
			stExpectItemSeats(t, "GET after expiry", g, want)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("order never expired: %v", g)
		}
		time.Sleep(500 * time.Millisecond)
	}
	stExpectMap(t, w, map[string]string{"M1": "available", "m2": "available"})
	stExpectItemSeats(t, "/me/orders after expiry", stListed(t, ordGet(t, base, "/api/me/orders", buyer)["items"].([]any), id), want)
}

// D37 for a waitlist promotion: "A freed seat goes to the first person in line, as a pending
// order for that seat." That pending order has no tickets, so its item names the seat, on
// every view and in the waitlist.promoted webhook.
func TestSeatPromotedOrderNamesSeat(t *testing.T) {
	base := baseURL(t)
	w := stNewWorld(t, base, []string{"p1", "P2"}, nil)
	r := do(t, "POST", base+"/api/orgs/"+w.orgID+"/webhooks", w.owner,
		map[string]any{"url": "https://example.com/hook", "events": []string{"waitlist.promoted"}})
	if r.Status != 201 {
		t.Fatalf("register waitlist.promoted: %d %s", r.Status, r.Body)
	}
	_, _, b1 := newUser(t, base)
	_, _, waiter := newUser(t, base)
	o, _ := ordCreated(t, stOrder(t, w, b1, "P1", "p2"))
	tickets := stPay(t, base, b1, o["id"].(string))
	if r := do(t, "POST", base+wlPath(w.eventID, w.ttID, ""), waiter, nil); r.Status != 201 {
		t.Fatalf("join waitlist: %d %s", r.Status, r.Body)
	}
	var p2 string
	for _, x := range tickets {
		if m := x.(map[string]any); m["seat"] == "P2" {
			p2 = m["id"].(string)
		}
	}
	if r, err := rfRefund(base, w.owner, w.orgID, o["id"].(string), ordKey(), []string{p2}); err != nil || r.Status != 201 {
		t.Fatalf("refund: %v %d %s", err, r.Status, r.Body)
	}
	want := map[string]string{w.ttID: "[P2]"}
	mine := ordGet(t, base, "/api/me/orders", waiter)["items"].([]any)
	if len(mine) != 1 || mine[0].(map[string]any)["status"] != "pending" {
		t.Fatalf("waiter orders %v", mine)
	}
	po := mine[0].(map[string]any)
	stExpectItemSeats(t, "promoted, /me/orders", po, want)
	v := ordGet(t, base, "/api/orders/"+po["id"].(string), waiter)
	if len(v["tickets"].([]any)) != 0 {
		t.Fatalf("a pending order has no tickets: %v", v)
	}
	stExpectItemSeats(t, "promoted, GET /api/orders/{id}", v["order"].(map[string]any), want)
	// The refunded order still names both seats it bought.
	stExpectItemSeats(t, "partly refunded", ordGet(t, base, "/api/orders/"+o["id"].(string), b1)["order"].(map[string]any),
		map[string]string{w.ttID: "[p1 P2]"})

	out := ckQuery(t, `SELECT convert_from(payload, 'UTF8') FROM webhook_events WHERE org_id = $1 AND type = 'waitlist.promoted'`, w.orgID)
	lines := strings.Split(out, "\n")
	if out == "" || len(lines) != 1 {
		t.Fatalf("want exactly one waitlist.promoted outbox row, got %q", out)
	}
	var p struct {
		Data struct {
			Order map[string]any `json:"order"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &p); err != nil || p.Data.Order["id"] != po["id"] {
		t.Fatalf("payload %s: %v", lines[0], err)
	}
	stExpectItemSeats(t, "waitlist.promoted webhook", p.Data.Order, want)
}
