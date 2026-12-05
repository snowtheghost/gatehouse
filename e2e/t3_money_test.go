package e2e

// Addendum A on the money side (piece T3): the org order list and order detail follow what a
// staff member covers; refunds, the ledger and webhooks follow what a lead leads; a lead's
// webhook receives only events for events its lead leads when the event fires.
//
// Teams and members are made through T1's routes. An event's team is set with SQL (t3SetTeam,
// GATEHOUSE_E2E_PSQL) so these tests do not wait for T2's team_id on create and PATCH. What a
// webhook receives is read from the outbox (webhook_events): one row per webhook per event,
// written in the same transaction as the action, so no receiver is needed.
//
// The tree (as in hidden-tests/test_12_teams.py):
//
//	Toronto (root) > Music, Sports        Montreal (root)
//	leadTor  lead of Toronto    covers and leads Toronto, Music, Sports
//	leadMus  lead of Music      covers and leads Music (never up, never sideways)
//	memMus   member of Music    covers Music, leads nothing
//	free     staff in no team   covers everything, leads nothing
//
// Events none (no team), tor, mus, spo, mtl: each published with one paid order.

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type t3Event struct {
	id, tt, order string
	tickets       []rfTicket
	price         int64
}

type t3World struct {
	base, orgID, owner                     string
	toronto, music, sports, montreal       string // team ids
	leadTor, leadMus, memMus, free, buyer  string // tokens
	leadTorID, leadMusID, memMusID, freeID string
	ev                                     map[string]t3Event // none, tor, mus, spo, mtl
}

// hookURL is a documentation address (TEST-NET-3): registration accepts it, and a delivery
// attempt reaches no one. The tests read the outbox, not deliveries.
const t3HookURL = "https://203.0.113.10/t3"

func t3Team(t *testing.T, base, token, orgID, name, parent string) string {
	t.Helper()
	body := map[string]any{"name": name}
	if parent != "" {
		body["parent_team_id"] = parent
	}
	r := do(t, "POST", base+"/api/orgs/"+orgID+"/teams", token, body)
	if r.Status != 201 {
		t.Fatalf("create team: %d %s", r.Status, r.Body)
	}
	return r.json(t)["team"].(map[string]any)["id"].(string)
}

func t3Join(t *testing.T, base, token, orgID, teamID, userID, role string) {
	t.Helper()
	r := do(t, "POST", base+"/api/orgs/"+orgID+"/teams/"+teamID+"/members", token, map[string]any{"user_id": userID, "role": role})
	if r.Status != 201 {
		t.Fatalf("join team: %d %s", r.Status, r.Body)
	}
}

func t3Leave(t *testing.T, base, token, orgID, teamID, userID string) {
	t.Helper()
	r := do(t, "DELETE", base+"/api/orgs/"+orgID+"/teams/"+teamID+"/members/"+userID, token, nil)
	if r.Status != 204 {
		t.Fatalf("leave team: %d %s", r.Status, r.Body)
	}
}

// t3Staff adds a fresh user to the org as staff and returns its id and token.
func t3Staff(t *testing.T, base, owner, orgID string) (string, string) {
	t.Helper()
	id, email, tok := newUser(t, base)
	addMember(t, base, owner, orgID, email, "staff")
	return id, tok
}

// t3SetTeam puts an event in a team (test setup: T2 owns setting it through the API).
func t3SetTeam(t *testing.T, orgID, eventID, teamID string) {
	t.Helper()
	evSQL(t, `UPDATE events SET team_id = $1 WHERE id = $2 AND org_id = $3`, teamID, eventID, orgID)
}

// t3Sale makes a published event in teamID ("" for none) with one ticket type of price.
func t3Sale(t *testing.T, base, owner, orgID, teamID string, price int64) t3Event {
	t.Helper()
	if teamID == "" {
		evSQL(t, `SELECT 1`) // skip early without GATEHOUSE_E2E_PSQL, like every other setup here
	}
	id := ordNewEvent(t, base, owner, orgID, nil)
	tt := ordNewTT(t, base, owner, orgID, id, map[string]any{"price_cents": price, "quantity": 200, "max_per_order": 10})
	if teamID != "" {
		t3SetTeam(t, orgID, id, teamID)
	}
	ordPublish(t, base, owner, orgID, id)
	return t3Event{id: id, tt: tt, price: price}
}

// t3Buy places and pays buyer's order of one ticket of e and returns the order id and tickets.
func t3Buy(t *testing.T, base, buyer string, e t3Event) (string, []rfTicket) {
	t.Helper()
	o, _ := ordCreated(t, ordPost(t, base, buyer, e.id, ordKey(), ordItems(e.tt, 1)))
	id := o["id"].(string)
	if e.price > 0 {
		if err := rfPay(base, buyer, id); err != nil {
			t.Fatal(err)
		}
	}
	return id, rfTickets(t, base, buyer, id)
}

func t3NewWorld(t *testing.T, base string) t3World {
	t.Helper()
	w := t3World{base: base, ev: map[string]t3Event{}}
	_, _, w.owner = newUser(t, base)
	w.orgID = createOrg(t, base, w.owner)["id"].(string)
	w.toronto = t3Team(t, base, w.owner, w.orgID, "Toronto", "")
	w.music = t3Team(t, base, w.owner, w.orgID, "Music", w.toronto)
	w.sports = t3Team(t, base, w.owner, w.orgID, "Sports", w.toronto)
	w.montreal = t3Team(t, base, w.owner, w.orgID, "Montreal", "")
	w.leadTorID, w.leadTor = t3Staff(t, base, w.owner, w.orgID)
	w.leadMusID, w.leadMus = t3Staff(t, base, w.owner, w.orgID)
	w.memMusID, w.memMus = t3Staff(t, base, w.owner, w.orgID)
	w.freeID, w.free = t3Staff(t, base, w.owner, w.orgID)
	t3Join(t, base, w.owner, w.orgID, w.toronto, w.leadTorID, "lead")
	t3Join(t, base, w.owner, w.orgID, w.music, w.leadMusID, "lead")
	t3Join(t, base, w.owner, w.orgID, w.music, w.memMusID, "member")
	_, _, w.buyer = newUser(t, base)
	teams := map[string]string{"none": "", "tor": w.toronto, "mus": w.music, "spo": w.sports, "mtl": w.montreal}
	prices := map[string]int64{"none": 100, "tor": 200, "mus": 400, "spo": 800, "mtl": 1600}
	for _, k := range []string{"none", "tor", "mus", "spo", "mtl"} {
		e := t3Sale(t, base, w.owner, w.orgID, teams[k], prices[k])
		e.order, e.tickets = t3Buy(t, base, w.buyer, e)
		w.ev[k] = e
	}
	return w
}

func (w t3World) org(tail string) string { return w.base + "/api/orgs/" + w.orgID + tail }

func (w t3World) orders(keys string) []string {
	var out []string
	for _, k := range strings.Fields(keys) {
		out = append(out, w.ev[k].order)
	}
	slices.Sort(out)
	return out
}

// t3All follows next_cursor from url (which has no query yet) with ?limit=n and returns every
// item and the body of every page.
func t3All(t *testing.T, url, token string, n int) ([]map[string]any, []map[string]any) {
	t.Helper()
	var all, pages []map[string]any
	next := ""
	for {
		u := fmt.Sprintf("%s?limit=%d", url, n)
		if next != "" {
			u += "&cursor=" + next
		}
		r := do(t, "GET", u, token, nil)
		if r.Status != 200 {
			t.Fatalf("GET %s: %d %s", u, r.Status, r.Body)
		}
		m := r.json(t)
		pages = append(pages, m)
		for _, x := range m["items"].([]any) {
			all = append(all, x.(map[string]any))
		}
		s, _ := m["next_cursor"].(string)
		if s == "" {
			return all, pages
		}
		next = s
	}
}

func t3IDs(items []map[string]any, field string) []string {
	out := make([]string, len(items))
	for i, x := range items {
		out[i] = x[field].(string)
	}
	slices.Sort(out)
	return out
}

func t3Refund(w t3World, token, key string, e t3Event) resp {
	r, err := rfRefund(w.base, token, w.orgID, e.order, key, []string{e.tickets[0].ID})
	if err != nil {
		panic(err)
	}
	return r
}

// Rule 8: "order lists ... are all filtered by the same rule", in SQL, on every page.
func TestT3OrgOrdersFilteredToCoveredEvents(t *testing.T) {
	w := t3NewWorld(t, baseURL(t))
	for _, c := range []struct{ name, tok, keys string }{
		{"owner", w.owner, "none tor mus spo mtl"},
		{"free", w.free, "none tor mus spo mtl"},
		{"leadTor", w.leadTor, "none tor mus spo"},
		{"leadMus", w.leadMus, "none mus"},
		{"memMus", w.memMus, "none mus"},
	} {
		got, _ := t3All(t, w.org("/orders"), c.tok, 1)
		if ids := t3IDs(got, "id"); !slices.Equal(ids, w.orders(c.keys)) {
			t.Errorf("%s: org orders %v, want %v (%s)", c.name, ids, w.orders(c.keys), c.keys)
		}
	}
}

// Rule 8: someone else's order for an event a staff member cannot see is 404 on every
// /orders/{id} route; for an event they cover, view is 200 and pay/cancel 403 as before.
func TestT3OrderDetailFollowsCover(t *testing.T) {
	w := t3NewWorld(t, baseURL(t))
	for _, k := range []string{"tor", "spo", "mtl"} {
		id := w.ev[k].order
		expectErr(t, do(t, "GET", w.base+"/api/orders/"+id, w.leadMus, nil), 404, "not_found")
		expectErr(t, do(t, "GET", w.base+"/api/orders/"+id, w.memMus, nil), 404, "not_found")
		expectErr(t, do(t, "POST", w.base+"/api/orders/"+id+"/pay", w.memMus, map[string]any{"card_number": rfCard}), 404, "not_found")
		expectErr(t, do(t, "POST", w.base+"/api/orders/"+id+"/cancel", w.memMus, nil), 404, "not_found")
	}
	for _, k := range []string{"none", "mus"} {
		id := w.ev[k].order
		if r := do(t, "GET", w.base+"/api/orders/"+id, w.memMus, nil); r.Status != 200 {
			t.Fatalf("covered %s: %d %s", k, r.Status, r.Body)
		}
		expectErr(t, do(t, "POST", w.base+"/api/orders/"+id+"/cancel", w.memMus, nil), 403, "forbidden")
		expectErr(t, do(t, "POST", w.base+"/api/orders/"+id+"/pay", w.memMus, map[string]any{"card_number": rfCard}), 403, "forbidden")
	}
	for _, tok := range []string{w.owner, w.free, w.leadTor} { // up the tree is never needed: leadTor covers spo below
		if r := do(t, "GET", w.base+"/api/orders/"+w.ev["spo"].order, tok, nil); r.Status != 200 {
			t.Fatalf("spo order: %d %s", r.Status, r.Body)
		}
	}
	expectErr(t, do(t, "GET", w.base+"/api/orders/"+w.ev["mtl"].order, w.leadTor, nil), 404, "not_found") // sideways
}

// Rule 9: buyers keep their own orders and tickets, including staff buying into an event
// they cannot see as staff.
func TestT3BuyersUnaffected(t *testing.T) {
	w := t3NewWorld(t, baseURL(t))
	if got := len(items(t, do(t, "GET", w.base+"/api/me/orders", w.buyer, nil))); got != 5 {
		t.Fatalf("buyer's orders: %d, want 5", got)
	}
	if got := len(items(t, do(t, "GET", w.base+"/api/me/tickets", w.buyer, nil))); got != 5 {
		t.Fatalf("buyer's tickets: %d, want 5", got)
	}
	for k, e := range w.ev {
		if r := do(t, "GET", w.base+"/api/orders/"+e.order, w.buyer, nil); r.Status != 200 {
			t.Fatalf("buyer's %s order: %d %s", k, r.Status, r.Body)
		}
	}
	mtl := w.ev["mtl"]
	o, _ := ordCreated(t, ordPost(t, w.base, w.memMus, mtl.id, ordKey(), ordItems(mtl.tt, 1)))
	own := o["id"].(string)
	if r := do(t, "GET", w.base+"/api/orders/"+own, w.memMus, nil); r.Status != 200 {
		t.Fatalf("own order on a hidden event: %d %s", r.Status, r.Body)
	}
	if err := rfPay(w.base, w.memMus, own); err != nil {
		t.Fatal(err)
	}
	o2, _ := ordCreated(t, ordPost(t, w.base, w.memMus, mtl.id, ordKey(), ordItems(mtl.tt, 1)))
	if r := do(t, "POST", w.base+"/api/orders/"+o2["id"].(string)+"/cancel", w.memMus, nil); r.Status != 200 {
		t.Fatalf("cancel own order on a hidden event: %d %s", r.Status, r.Body)
	}
	if ids := t3IDs(items(t, do(t, "GET", w.base+"/api/me/orders", w.memMus, nil)), "id"); !slices.Contains(ids, own) {
		t.Fatalf("own order missing from /me/orders: %v", ids)
	}
	listed, _ := t3All(t, w.org("/orders"), w.memMus, 50)
	if slices.Contains(t3IDs(listed, "id"), own) {
		t.Fatal("own order on a hidden event is in the org order list for team staff")
	}
}

// "A lead can refund orders for events they lead"; D15: covers but does not lead 403,
// cannot see 404. The error order holds: 404 and 403 come before the body's 400.
func TestT3RefundByScope(t *testing.T) {
	w := t3NewWorld(t, baseURL(t))
	expectErr(t, t3Refund(w, w.memMus, ordKey(), w.ev["mus"]), 403, "forbidden")   // a member is not a lead
	expectErr(t, t3Refund(w, w.free, ordKey(), w.ev["mus"]), 403, "forbidden")     // staff in no team, as before
	expectErr(t, t3Refund(w, w.leadMus, ordKey(), w.ev["none"]), 403, "forbidden") // nobody leads a no-team event
	expectErr(t, t3Refund(w, w.leadMus, ordKey(), w.ev["tor"]), 404, "not_found")  // never up
	expectErr(t, t3Refund(w, w.leadMus, ordKey(), w.ev["spo"]), 404, "not_found")  // never sideways
	expectErr(t, t3Refund(w, w.leadTor, ordKey(), w.ev["mtl"]), 404, "not_found")
	// error order: 404 and 403 before a missing key or a bad body (400)
	expectErr(t, t3Refund(w, w.leadMus, "", w.ev["tor"]), 404, "not_found")
	expectErr(t, t3Refund(w, w.memMus, "", w.ev["mus"]), 403, "forbidden")
	r, _ := ordSend("POST", w.org("/orders/"+w.ev["mus"].order+"/refunds"), w.leadMus, ordKey(), "{")
	expectErr(t, r, 400, "validation_error")
	if _, _, s := rfLedger(t, w.base, w.owner, w.orgID, ""); rfSummary(s)[1] != 0 {
		t.Fatalf("a refused refund refunded something: %v", s)
	}
	if r := t3Refund(w, w.leadMus, ordKey(), w.ev["mus"]); r.Status != 201 {
		t.Fatalf("lead refunds their event: %d %s", r.Status, r.Body)
	}
	if r := t3Refund(w, w.leadTor, ordKey(), w.ev["spo"]); r.Status != 201 { // down the tree
		t.Fatalf("lead refunds below their team: %d %s", r.Status, r.Body)
	}
	if r := t3Refund(w, w.owner, ordKey(), w.ev["none"]); r.Status != 201 { // the owner as before
		t.Fatalf("owner refund: %d %s", r.Status, r.Body)
	}
	if got := rfOrderStatus(t, w.base, w.buyer, w.ev["mus"].order); got != "refunded" {
		t.Fatalf("status %q", got)
	}
}

// "A lead can view the ledger. It only contains entries for events they lead, and summary
// covers the same entries", the same summary on every page; staff who lead nothing 403 (D16).
func TestT3LedgerIsTheLeadsSlice(t *testing.T) {
	w := t3NewWorld(t, baseURL(t))
	// more entries, so the slice spans several pages: a second order and a refund in each event
	for _, k := range []string{"none", "tor", "mus", "spo", "mtl"} {
		e := w.ev[k]
		id, tk := t3Buy(t, w.base, w.buyer, e)
		if r := t3Refund(w, w.owner, ordKey(), t3Event{order: id, tickets: tk}); r.Status != 201 {
			t.Fatalf("refund: %d %s", r.Status, r.Body)
		}
	}
	for _, c := range []struct {
		name, tok, keys string
	}{
		{"owner", w.owner, "none tor mus spo mtl"},
		{"leadTor", w.leadTor, "tor mus spo"},
		{"leadMus", w.leadMus, "mus"},
	} {
		var wantGross int64
		for _, k := range strings.Fields(c.keys) {
			wantGross += 2 * w.ev[k].price
		}
		got, pages := t3All(t, w.org("/ledger"), c.tok, 2)
		var gross, refunded int64
		orderSet := map[string]bool{}
		for _, x := range got {
			orderSet[x["order_id"].(string)] = true
			if x["org_id"] != w.orgID { // spec: "Ledger entry | org, order, type, amount_cents, created_at"
				t.Errorf("%s: entry %v has org_id %v, want %s", c.name, x["id"], x["org_id"], w.orgID)
			}
			switch x["type"] {
			case "payment":
				gross += int64(x["amount_cents"].(float64))
			case "refund":
				refunded += int64(x["amount_cents"].(float64))
			}
		}
		if len(got) != 3*len(strings.Fields(c.keys)) || gross != wantGross {
			t.Errorf("%s: %d entries, gross %d; want %d entries, gross %d", c.name, len(got), gross, 3*len(strings.Fields(c.keys)), wantGross)
		}
		for _, k := range []string{"none", "tor", "mus", "spo", "mtl"} {
			if orderSet[w.ev[k].order] != strings.Contains(" "+c.keys+" ", " "+k+" ") {
				t.Errorf("%s: order of %s listed = %v", c.name, k, orderSet[w.ev[k].order])
			}
		}
		for i, p := range pages {
			if s := rfSummary(p["summary"].(map[string]any)); s != [3]int64{gross, refunded, gross - refunded} {
				t.Errorf("%s page %d: summary %v, listed entries sum to %v", c.name, i, s, [3]int64{gross, refunded, gross - refunded})
			}
		}
		if len(pages) < 2 {
			t.Errorf("%s: %d pages, want several", c.name, len(pages))
		}
	}
	for _, tok := range []string{w.memMus, w.free} {
		expectErr(t, do(t, "GET", w.org("/ledger"), tok, nil), 403, "forbidden")
		expectErr(t, do(t, "GET", w.org("/ledger?limit=0"), tok, nil), 403, "forbidden") // 403 before 400
	}
}

func t3Hook(t *testing.T, w t3World, token string, events ...string) string {
	t.Helper()
	r := do(t, "POST", w.org("/webhooks"), token, map[string]any{"url": t3HookURL, "events": events})
	if r.Status != 201 {
		t.Fatalf("create webhook: %d %s", r.Status, r.Body)
	}
	id := r.json(t)["webhook"].(map[string]any)["id"].(string)
	t.Cleanup(func() { // stop the worker trying an address that answers nobody: retire every row not
		// being sent right now (a row in flight is locked and waits out the 5 s send timeout), then delete
		evSQL(t, `UPDATE webhook_events SET status = 'failed' WHERE id IN (SELECT id FROM webhook_events
			WHERE webhook_id = $1 AND org_id = $2 AND status = 'pending' FOR UPDATE SKIP LOCKED);
			DELETE FROM webhooks WHERE id = $1 AND org_id = $2`, id, w.orgID)
	})
	return id
}

// "A lead can create, list and delete webhooks ... the lead only sees and deletes their own
// webhooks"; owners list every webhook and delete any; staff who lead nothing 403 (D16).
func TestT3WebhookRoutesForLeads(t *testing.T) {
	w := t3NewWorld(t, baseURL(t))
	mine := t3Hook(t, w, w.leadMus, "order.paid")
	other := t3Hook(t, w, w.leadTor, "order.paid")
	owners := t3Hook(t, w, w.owner, "order.paid")
	for _, tok := range []string{w.memMus, w.free} {
		expectErr(t, do(t, "POST", w.org("/webhooks"), tok, map[string]any{"url": t3HookURL, "events": []string{"order.paid"}}), 403, "forbidden")
		expectErr(t, do(t, "POST", w.org("/webhooks"), tok, "{"), 403, "forbidden") // 403 before 400
		expectErr(t, do(t, "GET", w.org("/webhooks"), tok, nil), 403, "forbidden")
		expectErr(t, do(t, "DELETE", w.org("/webhooks/"+mine), tok, nil), 403, "forbidden")
		expectErr(t, do(t, "GET", w.org("/webhooks/"+mine+"/deliveries"), tok, nil), 403, "forbidden")
	}
	if ids := t3IDs(items(t, do(t, "GET", w.org("/webhooks"), w.leadMus, nil)), "id"); !slices.Equal(ids, []string{mine}) {
		t.Fatalf("lead lists %v, want only their own %s", ids, mine)
	}
	all := t3IDs(items(t, do(t, "GET", w.org("/webhooks"), w.owner, nil)), "id")
	for _, id := range []string{mine, other, owners} {
		if !slices.Contains(all, id) {
			t.Fatalf("owner's list %v misses %s", all, id)
		}
	}
	for _, id := range []string{other, owners} {
		expectErr(t, do(t, "DELETE", w.org("/webhooks/"+id), w.leadMus, nil), 404, "not_found")
		expectErr(t, do(t, "GET", w.org("/webhooks/"+id+"/deliveries"), w.leadMus, nil), 404, "not_found")
	}
	if r := do(t, "GET", w.org("/webhooks/"+mine+"/deliveries"), w.leadMus, nil); r.Status != 200 {
		t.Fatalf("own deliveries: %d %s", r.Status, r.Body)
	}
	if r := do(t, "DELETE", w.org("/webhooks/"+mine), w.leadMus, nil); r.Status != 204 {
		t.Fatalf("delete own: %d %s", r.Status, r.Body)
	}
	if r := do(t, "DELETE", w.org("/webhooks/"+other), w.owner, nil); r.Status != 204 { // the owner deletes a lead's
		t.Fatalf("owner deletes a lead's webhook: %d %s", r.Status, r.Body)
	}
	if got := items(t, do(t, "GET", w.org("/webhooks"), w.leadMus, nil)); len(got) != 0 {
		t.Fatalf("lead still lists %v", got)
	}
}

// t3Outbox is what the outbox holds for webhook id: "type:order or event id" per row, sorted.
func t3Outbox(t *testing.T, id string) []string {
	t.Helper()
	out := evSQL(t, `SELECT coalesce(string_agg(x, ',' ORDER BY x), '') FROM (
		SELECT type || ':' || coalesce(p->'data'->'order'->>'id', p->'data'->'ticket'->>'order_id', p->'data'->'event'->>'id') AS x
		FROM (SELECT type, convert_from(payload, 'UTF8')::jsonb AS p FROM webhook_events WHERE webhook_id = $1) r) s`, id)
	if out == "" {
		return nil
	}
	return strings.Split(out, ",")
}

func t3Rows(typ string, ids ...string) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = typ + ":" + id
	}
	return out
}

func t3Sorted(parts ...[]string) []string {
	var out []string
	for _, p := range parts {
		out = append(out, p...)
	}
	slices.Sort(out)
	return out
}

// "A lead's webhook belongs to that lead: it only receives events for events the lead leads
// when the event fires ... Webhooks created by an org owner receive everything, as before."
// Every kind of emit: a paid order, a free order, a check-in, a refund, an event cancel.
func TestT3LeadWebhooksReceiveOnlyLedEvents(t *testing.T) {
	w := t3NewWorld(t, baseURL(t))
	all := []string{"order.paid", "order.refunded", "ticket.checked_in", "event.cancelled", "waitlist.promoted"}
	owner := t3Hook(t, w, w.owner, all...)
	mus := t3Hook(t, w, w.leadMus, all...)
	tor := t3Hook(t, w, w.leadTor, all...)
	paid := map[string]string{}
	for _, k := range []string{"none", "tor", "mus", "spo", "mtl"} {
		paid[k], _ = t3Buy(t, w.base, w.buyer, w.ev[k])
	}
	free := t3Sale(t, w.base, w.owner, w.orgID, w.music, 0) // a free order is paid at once (orders, not payments)
	freeOrder, _ := t3Buy(t, w.base, w.buyer, free)
	spo := w.ev["spo"]
	if r := do(t, "POST", w.org("/events/"+spo.id+"/check-in"), w.owner, map[string]any{"code": spo.tickets[0].Code}); r.Status != 200 {
		t.Fatalf("check-in: %d %s", r.Status, r.Body)
	}
	spoOrder, spoTickets := t3Buy(t, w.base, w.buyer, spo)
	if r := t3Refund(w, w.leadTor, ordKey(), t3Event{order: spoOrder, tickets: spoTickets}); r.Status != 201 {
		t.Fatalf("refund: %d %s", r.Status, r.Body)
	}
	if r := do(t, "POST", w.org("/events/"+w.ev["mus"].id+"/cancel"), w.owner, nil); r.Status != 200 {
		t.Fatalf("cancel: %d %s", r.Status, r.Body)
	}
	// the cancel refunds both paid orders of the Music event (the world's and paid["mus"])
	musCancel := t3Sorted(t3Rows("event.cancelled", w.ev["mus"].id), t3Rows("order.refunded", w.ev["mus"].order, paid["mus"]))
	want := map[string][]string{
		owner: t3Sorted(t3Rows("order.paid", paid["none"], paid["tor"], paid["mus"], paid["spo"], paid["mtl"], freeOrder, spoOrder),
			t3Rows("ticket.checked_in", spo.order), t3Rows("order.refunded", spoOrder), musCancel),
		tor: t3Sorted(t3Rows("order.paid", paid["tor"], paid["mus"], paid["spo"], freeOrder, spoOrder),
			t3Rows("ticket.checked_in", spo.order), t3Rows("order.refunded", spoOrder), musCancel),
		mus: t3Sorted(t3Rows("order.paid", paid["mus"], freeOrder), musCancel),
	}
	for name, id := range map[string]string{"owner": owner, "leadTor": tor, "leadMus": mus} {
		if got := t3Outbox(t, id); !slices.Equal(got, want[id]) {
			t.Errorf("%s's webhook got\n %v\nwant\n %v", name, got, want[id])
		}
	}
}

// waitlist.promoted and the promoted free order's order.paid follow the event too.
func TestT3WaitlistEmitsFollowTheEvent(t *testing.T) {
	w := t3NewWorld(t, baseURL(t))
	mus := t3Hook(t, w, w.leadMus, "waitlist.promoted", "order.paid")
	tor := t3Hook(t, w, w.leadTor, "waitlist.promoted")
	e := t3Event{id: ordNewEvent(t, w.base, w.owner, w.orgID, nil), price: 300}
	e.tt = ordNewTT(t, w.base, w.owner, w.orgID, e.id, map[string]any{"price_cents": 300, "quantity": 1})
	t3SetTeam(t, w.orgID, e.id, w.sports)
	ordPublish(t, w.base, w.owner, w.orgID, e.id)
	sold, tk := t3Buy(t, w.base, w.buyer, e)
	_, _, waiter := newUser(t, w.base)
	if r := do(t, "POST", w.base+"/api/events/"+e.id+"/ticket-types/"+e.tt+"/waitlist", waiter, nil); r.Status != 201 {
		t.Fatalf("join waitlist: %d %s", r.Status, r.Body)
	}
	if r := t3Refund(w, w.leadTor, ordKey(), t3Event{order: sold, tickets: tk}); r.Status != 201 {
		t.Fatalf("refund: %d %s", r.Status, r.Body)
	}
	if got := t3Outbox(t, mus); len(got) != 0 {
		t.Errorf("Music lead's webhook got Sports events: %v", got)
	}
	if got := t3Outbox(t, tor); len(got) != 1 || !strings.HasPrefix(got[0], "waitlist.promoted:") {
		t.Errorf("Toronto lead's webhook: %v, want one waitlist.promoted", got)
	}
}

// "A lead whose team membership is removed keeps their webhooks, which receive nothing until
// they lead events again." D16: no lead routes meanwhile; the kept webhook is theirs again.
func TestT3FormerLeadWebhookReceivesNothing(t *testing.T) {
	w := t3NewWorld(t, baseURL(t))
	hook := t3Hook(t, w, w.leadMus, "order.paid")
	owner := t3Hook(t, w, w.owner, "order.paid")
	mus := w.ev["mus"]
	first, _ := t3Buy(t, w.base, w.buyer, mus)
	t3Leave(t, w.base, w.owner, w.orgID, w.music, w.leadMusID)
	gone, _ := t3Buy(t, w.base, w.buyer, mus)
	expectErr(t, do(t, "GET", w.org("/ledger"), w.leadMus, nil), 403, "forbidden")
	expectErr(t, do(t, "GET", w.org("/webhooks"), w.leadMus, nil), 403, "forbidden")
	expectErr(t, do(t, "DELETE", w.org("/webhooks/"+hook), w.leadMus, nil), 403, "forbidden")
	expectErr(t, t3Refund(w, w.leadMus, ordKey(), mus), 403, "forbidden")
	t3Join(t, w.base, w.owner, w.orgID, w.music, w.leadMusID, "member") // a member is not a lead
	member, _ := t3Buy(t, w.base, w.buyer, mus)
	t3Leave(t, w.base, w.owner, w.orgID, w.music, w.leadMusID)
	t3Join(t, w.base, w.owner, w.orgID, w.music, w.leadMusID, "lead")
	again, _ := t3Buy(t, w.base, w.buyer, mus)
	if got, want := t3Outbox(t, hook), t3Sorted(t3Rows("order.paid", first, again)); !slices.Equal(got, want) {
		t.Errorf("former lead's webhook got %v, want %v (not %s or %s)", got, want, gone, member)
	}
	if got := t3Outbox(t, owner); len(got) != 4 {
		t.Errorf("owner's webhook got %d rows, want 4: %v", len(got), got)
	}
	if ids := t3IDs(items(t, do(t, "GET", w.org("/webhooks"), w.leadMus, nil)), "id"); !slices.Equal(ids, []string{hook}) {
		t.Errorf("a lead again lists %v, want %s", ids, hook)
	}
}

// A refund by a lead racing that lead's removal from the team: each refund is either all
// before the removal (201, and the lead's webhook gets its order.refunded, decided in the
// same transaction) or all after it (403, nothing refunded). Never 201 with the webhook
// silent, which is a refund authorised by a lead-ship that was gone when it committed.
func TestT3RefundByLeadRacingRemoval(t *testing.T) {
	base := baseURL(t)
	const rounds, n = 4, 20
	for round := range rounds {
		_, _, owner := newUser(t, base)
		orgID := createOrg(t, base, owner)["id"].(string)
		music := t3Team(t, base, owner, orgID, "Music", "")
		leadID, lead := t3Staff(t, base, owner, orgID)
		t3Join(t, base, owner, orgID, music, leadID, "lead")
		w := t3World{base: base, orgID: orgID, owner: owner}
		hook := t3Hook(t, w, lead, "order.refunded")
		e := t3Sale(t, base, owner, orgID, music, 500)
		_, _, buyer := newUser(t, base)
		evs := make([]t3Event, n)
		for i := range evs {
			evs[i] = e
			evs[i].order, evs[i].tickets = t3Buy(t, base, buyer, e)
		}
		var removed resp
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			time.Sleep(time.Duration(round) * 5 * time.Millisecond)
			removed, _ = ordSend("DELETE", base+"/api/orgs/"+orgID+"/teams/"+music+"/members/"+leadID, owner, "", nil)
		}()
		rs, errs := ordParallel(n, func(i int) (resp, error) {
			return rfRefund(base, lead, orgID, evs[i].order, ordKey(), []string{evs[i].tickets[0].ID})
		})
		wg.Wait()
		if removed.Status != 204 {
			t.Fatalf("remove: %d %s", removed.Status, removed.Body)
		}
		var refunded []string
		for i, r := range rs {
			if errs[i] != nil {
				t.Fatal(errs[i])
			}
			status := rfOrderStatus(t, base, buyer, evs[i].order)
			switch {
			case r.Status == 201 && status == "refunded":
				refunded = append(refunded, evs[i].order)
			case r.Status == 403 && status == "paid":
			default:
				t.Fatalf("round %d refund %d: %d %s, order %s", round, i, r.Status, r.Body, status)
			}
		}
		if got, want := t3Outbox(t, hook), t3Sorted(t3Rows("order.refunded", refunded...)); !slices.Equal(got, want) {
			t.Fatalf("round %d: %d refunds went through but the lead's webhook got %d:\n got %v\nwant %v", round, len(refunded), len(got), got, want)
		}
		t.Logf("round %d: %d of %d refunds before the removal", round, len(refunded), n)
	}
}
