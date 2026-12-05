package e2e

// Ticket transfers (Addendum B, section 4; piece B4). Helpers are prefixed "tf" so they
// never clash with other pieces' helpers in this package. Everything goes through the API
// except the webhook outbox, which only SQL can show (GATEHOUSE_PSQL, as for check-in).

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// tfTransfer is POST /api/tickets/{id}/transfer. It never touches t, so it is safe from
// many goroutines.
func tfTransfer(base, token, ticketID string, body any) (resp, error) {
	return ordSend("POST", base+"/api/tickets/"+ticketID+"/transfer", token, "", body)
}

func tfTo(email string) map[string]any { return map[string]any{"to_email": email} }

// tfTransferOK transfers and checks 200 {ticket}; it returns the ticket.
func tfTransferOK(t *testing.T, base, token, ticketID, to string) map[string]any {
	t.Helper()
	r, err := tfTransfer(base, token, ticketID, tfTo(to))
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != 200 {
		t.Fatalf("transfer: %d %s", r.Status, r.Body)
	}
	tk, ok := r.json(t)["ticket"].(map[string]any)
	if !ok {
		t.Fatalf("not {ticket}: %s", r.Body)
	}
	return tk
}

func tfTransferErr(t *testing.T, base, token, ticketID string, body any, status int, code string) {
	t.Helper()
	r, err := tfTransfer(base, token, ticketID, body)
	if err != nil {
		t.Fatal(err)
	}
	expectErr(t, r, status, code)
}

// tfTicket is GET /api/tickets/{id} with a 200 check; it returns the ticket.
func tfTicket(t *testing.T, base, token, ticketID string) map[string]any {
	t.Helper()
	r := do(t, "GET", base+"/api/tickets/"+ticketID, token, nil)
	if r.Status != 200 {
		t.Fatalf("GET ticket: %d %s", r.Status, r.Body)
	}
	tk, ok := r.json(t)["ticket"].(map[string]any)
	if !ok {
		t.Fatalf("not {ticket}: %s", r.Body)
	}
	return tk
}

func tfCheckIn(w ordWorld, code string) (resp, error) {
	return ordSend("POST", w.base+"/api/orgs/"+w.orgID+"/events/"+w.eventID+"/check-in", w.owner, "",
		map[string]string{"code": code})
}

// tfWorld is a published event whose ticket type sells up to 20 per order.
func tfWorld(t *testing.T, base string) ordWorld {
	t.Helper()
	return ordNewWorld(t, base, map[string]any{"quantity": 200, "max_per_order": 20})
}

func tfByID(ts []map[string]any, id string) map[string]any {
	for _, x := range ts {
		if x["id"] == id {
			return x
		}
	}
	return nil
}

func tfMaps(raw []any) []map[string]any {
	out := make([]map[string]any, len(raw))
	for i, x := range raw {
		out[i] = x.(map[string]any)
	}
	return out
}

// "A transfer sets holder_email to to_email, issues a new code, and adds 1 to the ticket's
// transfer_count. The ticket keeps its id, its order, its seat and everything it cost."
// "The old code stops working at once. Checking in with it returns 404."
// "The new holder sees the ticket in GET /api/me/tickets. The previous holder no longer does."
// D34: the transfer's own response has no code key.
func TestTransferMovesTheTicket(t *testing.T) {
	base := baseURL(t)
	w := tfWorld(t, base)
	_, _, buyer := newUser(t, base)
	_, toEmail, recipient := newUser(t, base)
	orderID, _, ts := rfBuy(t, w, buyer, 2)
	before := tfTicket(t, base, buyer, ts[0].ID)

	sent := strings.ToUpper(toEmail) // stored as sent, matched without case (D32)
	got := tfTransferOK(t, base, buyer, ts[0].ID, sent)
	if _, has := got["code"]; has {
		t.Fatalf("the transfer's response carries a code key (D34): %v", got)
	}
	if got["holder_email"] != sent || got["transfer_count"] != float64(1) || got["status"] != "valid" {
		t.Fatalf("transferred ticket: %v", got)
	}
	for _, k := range []string{"id", "order_id", "event_id", "ticket_type_id", "price_paid_cents", "fee_cents", "tax_cents", "refunded_cents"} {
		if got[k] != before[k] {
			t.Fatalf("%s changed: %v -> %v", k, before[k], got[k])
		}
	}
	if got["order_id"] != orderID {
		t.Fatalf("order_id %v, want %s", got["order_id"], orderID)
	}

	mine := tfTicket(t, base, recipient, ts[0].ID)
	newCode, _ := mine["code"].(string)
	if newCode == "" || newCode == ts[0].Code || mine["holder_email"] != sent || mine["transfer_count"] != float64(1) {
		t.Fatalf("new holder's view: %v (old code %s)", mine, ts[0].Code)
	}
	expectErr(t, do(t, "GET", base+"/api/tickets/"+ts[0].ID, buyer, nil), 404, "not_found")

	if tfByID(items(t, do(t, "GET", base+"/api/me/tickets", recipient, nil)), ts[0].ID) == nil {
		t.Fatal("the new holder does not see the ticket in /me/tickets")
	}
	left := items(t, do(t, "GET", base+"/api/me/tickets", buyer, nil))
	if tfByID(left, ts[0].ID) != nil || tfByID(left, ts[1].ID) == nil {
		t.Fatalf("the buyer's /me/tickets after the transfer: %v", left)
	}

	r, err := tfCheckIn(w, ts[0].Code)
	if err != nil {
		t.Fatal(err)
	}
	expectErr(t, r, 404, "not_found")
	if r, _ = tfCheckIn(w, newCode); r.Status != 200 {
		t.Fatalf("check-in with the new code: %d %s", r.Status, r.Body)
	}
	if r := do(t, "GET", w.base+"/api/orgs/"+w.orgID+"/events/"+w.eventID+"/attendees", w.owner, nil); tfByID(items(t, r), ts[0].ID)["holder_email"] != sent {
		t.Fatalf("attendee list does not show the current holder: %s", r.Body)
	}
}

// "The current holder is the authenticated user whose email matches the ticket's
// holder_email, ignoring case. Anyone else gets 404 on both routes, including the buyer once
// the ticket has been passed on." D31: org owners and staff included.
func TestTicketRoutesAreTheHoldersOnly(t *testing.T) {
	base := baseURL(t)
	w := tfWorld(t, base)
	_, staffEmail, staff := newUser(t, base)
	addMember(t, base, w.owner, w.orgID, staffEmail, "staff")
	_, _, stranger := newUser(t, base)
	_, buyerEmail, buyer := newUser(t, base)
	_, _, ts := rfBuy(t, w, buyer, 1)
	id := ts[0].ID

	if tk := tfTicket(t, base, buyer, id); tk["code"] != ts[0].Code || tk["holder_email"] != buyerEmail || tk["transfer_count"] != float64(0) {
		t.Fatalf("holder's view: %v", tk)
	}
	for name, tok := range map[string]string{"owner": w.owner, "staff": staff, "stranger": stranger} {
		r := do(t, "GET", base+"/api/tickets/"+id, tok, nil)
		if r.Status != 404 {
			t.Fatalf("%s GET: %d %s", name, r.Status, r.Body)
		}
		expectErr(t, r, 404, "not_found")
		tfTransferErr(t, base, tok, id, tfTo(uniqEmail()), 404, "not_found")
		tfTransferErr(t, base, tok, id, tfTo("not an email"), 404, "not_found") // 404 before 400
	}
	expectErr(t, do(t, "GET", base+"/api/tickets/"+id, "", nil), 401, "unauthenticated")
	tfTransferErr(t, base, "", id, tfTo(uniqEmail()), 401, "unauthenticated")
	expectErr(t, do(t, "GET", base+"/api/tickets/tkt_doesnotexist", buyer, nil), 404, "not_found")
	tfTransferErr(t, base, buyer, "tkt_doesnotexist", tfTo(uniqEmail()), 404, "not_found")
	if tk := tfTicket(t, base, buyer, id); tk["transfer_count"] != float64(0) {
		t.Fatalf("someone else's attempt changed the ticket: %v", tk)
	}
}

// "to_email must be a valid email, and different from the current holder's email, otherwise
// 400. The recipient doesn't need an account." D31: 400 before the 409s.
func TestTransferValidation(t *testing.T) {
	base := baseURL(t)
	w := tfWorld(t, base)
	_, buyerEmail, buyer := newUser(t, base)
	orderID, _, ts := rfBuy(t, w, buyer, 2)
	id := ts[0].ID
	for _, body := range []any{
		tfTo("not an email"), tfTo(""), tfTo("a@b"), tfTo(" " + uniqEmail()), map[string]any{},
		map[string]any{"to_email": nil}, map[string]any{"to_email": 42}, `{"to_email":`,
		map[string]any{"to_email": uniqEmail(), "extra": 1},
		tfTo(buyerEmail), tfTo(strings.ToUpper(buyerEmail)),
	} {
		tfTransferErr(t, base, buyer, id, body, 400, "validation_error")
	}
	if tk := tfTicket(t, base, buyer, id); tk["transfer_count"] != float64(0) || tk["code"] != ts[0].Code {
		t.Fatalf("a refused transfer changed the ticket: %v", tk)
	}
	// No account needed: the ticket moves to an address nobody has registered.
	if tk := tfTransferOK(t, base, buyer, id, uniqEmail()); tk["transfer_count"] != float64(1) {
		t.Fatalf("transfer to an address with no account: %v", tk)
	}
	// 400 comes before 409: a void ticket with a bad address is 400.
	rfRefundOK(t, w, orderID, []string{ts[1].ID})
	tfTransferErr(t, base, buyer, ts[1].ID, tfTo("nope"), 400, "validation_error")
	tfTransferErr(t, base, buyer, ts[1].ID, tfTo(uniqEmail()), 409, "ticket_void")
}

// "Only a valid ticket can be transferred. A void ticket returns 409 ticket_void. A
// checked-in ticket returns 409 ticket_checked_in." "Transfers are allowed only while the
// event is published and hasn't started. Otherwise 409 transfer_closed." D31's order.
func TestTransferStates(t *testing.T) {
	base := baseURL(t)
	w := tfWorld(t, base)
	_, _, buyer := newUser(t, base)
	orderID, _, ts := rfBuy(t, w, buyer, 4)

	rfRefundOK(t, w, orderID, []string{ts[0].ID})
	tfTransferErr(t, base, buyer, ts[0].ID, tfTo(uniqEmail()), 409, "ticket_void")
	if r, _ := tfCheckIn(w, ts[1].Code); r.Status != 200 {
		t.Fatalf("check-in: %d %s", r.Status, r.Body)
	}
	tfTransferErr(t, base, buyer, ts[1].ID, tfTo(uniqEmail()), 409, "ticket_checked_in")

	// The event starts (moved into the past): closed, but void and checked in still come first.
	r := do(t, "PATCH", base+"/api/orgs/"+w.orgID+"/events/"+w.eventID, w.owner,
		map[string]any{"starts_at_local": "2020-01-01T10:00", "ends_at_local": "2020-01-01T12:00"})
	if r.Status != 200 {
		t.Fatalf("patch event: %d %s", r.Status, r.Body)
	}
	tfTransferErr(t, base, buyer, ts[2].ID, tfTo(uniqEmail()), 409, "transfer_closed")
	tfTransferErr(t, base, buyer, ts[0].ID, tfTo(uniqEmail()), 409, "ticket_void")
	tfTransferErr(t, base, buyer, ts[1].ID, tfTo(uniqEmail()), 409, "ticket_checked_in")
	if tk := tfTicket(t, base, buyer, ts[2].ID); tk["status"] != "valid" || tk["transfer_count"] != float64(0) {
		t.Fatalf("closed transfer changed the ticket: %v", tk)
	}

	// A cancelled event voids its tickets, so a transfer answers ticket_void (D31).
	w2 := tfWorld(t, base)
	_, _, ts2 := rfBuy(t, w2, buyer, 1)
	if r := do(t, "POST", base+"/api/orgs/"+w2.orgID+"/events/"+w2.eventID+"/cancel", w2.owner, nil); r.Status != 200 {
		t.Fatalf("cancel event: %d %s", r.Status, r.Body)
	}
	tfTransferErr(t, base, buyer, ts2[0].ID, tfTo(uniqEmail()), 409, "ticket_void")
}

// "A ticket can be transferred at most 3 times. The fourth attempt returns 409
// transfer_limit_reached."
func TestTransferLimitIsThree(t *testing.T) {
	base := baseURL(t)
	w := tfWorld(t, base)
	_, _, holder := newUser(t, base)
	_, _, ts := rfBuy(t, w, holder, 1)
	id := ts[0].ID
	for i := 1; i <= 3; i++ {
		_, next, nextTok := newUser(t, base)
		if tk := tfTransferOK(t, base, holder, id, next); tk["transfer_count"] != float64(i) {
			t.Fatalf("transfer %d: %v", i, tk)
		}
		holder = nextTok
	}
	tfTransferErr(t, base, holder, id, tfTo(uniqEmail()), 409, "transfer_limit_reached")
	tfTransferErr(t, base, holder, id, tfTo("bad"), 400, "validation_error") // 400 still first
	if tk := tfTicket(t, base, holder, id); tk["transfer_count"] != float64(3) || tk["status"] != "valid" {
		t.Fatalf("after the limit: %v", tk)
	}
}

// "GET /api/orders/{orderId} and GET /api/me/orders still show the buyer every ticket of
// their order, but without code for tickets someone else now holds. Their holder_email is
// shown." "Only the new holder and the org's owners and staff may see the new code." D32.
func TestBuyerViewsHideTheNewCode(t *testing.T) {
	base := baseURL(t)
	w := tfWorld(t, base)
	_, staffEmail, staff := newUser(t, base)
	addMember(t, base, w.owner, w.orgID, staffEmail, "staff")
	_, buyerEmail, buyer := newUser(t, base)
	_, toEmail, recipient := newUser(t, base)
	orderID, _, ts := rfBuy(t, w, buyer, 2)
	tfTransferOK(t, base, buyer, ts[0].ID, toEmail)
	newCode := tfTicket(t, base, recipient, ts[0].ID)["code"].(string)

	check := func(where string, tickets []map[string]any) {
		t.Helper()
		moved, kept := tfByID(tickets, ts[0].ID), tfByID(tickets, ts[1].ID)
		if moved == nil || kept == nil {
			t.Fatalf("%s: the buyer does not see every ticket of the order: %v", where, tickets)
		}
		if _, has := moved["code"]; has || moved["holder_email"] != toEmail {
			t.Fatalf("%s: transferred ticket shows %v", where, moved)
		}
		if kept["code"] != ts[1].Code || kept["holder_email"] != buyerEmail {
			t.Fatalf("%s: the buyer's own ticket: %v", where, kept)
		}
	}
	check("GET /api/orders/{id}", tfMaps(ordGet(t, base, "/api/orders/"+orderID, buyer)["tickets"].([]any)))
	var mine map[string]any
	for _, o := range items(t, do(t, "GET", base+"/api/me/orders", buyer, nil)) {
		if o["id"] == orderID {
			mine = o
		}
	}
	raw, ok := mine["tickets"].([]any)
	if !ok {
		t.Fatalf("/me/orders: no tickets on the order: %v", mine)
	}
	check("GET /api/me/orders", tfMaps(raw))

	for name, tok := range map[string]string{"owner": w.owner, "staff": staff} {
		org := tfMaps(ordGet(t, base, "/api/orders/"+orderID, tok)["tickets"].([]any))
		if tfByID(org, ts[0].ID)["code"] != newCode || tfByID(org, ts[1].ID)["code"] != ts[1].Code {
			t.Fatalf("%s's order view must keep codes: %v", name, org)
		}
	}
}

// "A transfer fires a ticket.transferred webhook. Its data holds the ticket without its
// code, plus from_email and to_email." D33. The type is accepted on registration.
func TestTransferWebhookHasNoCode(t *testing.T) {
	base := baseURL(t)
	w := tfWorld(t, base)
	r := do(t, "POST", base+"/api/orgs/"+w.orgID+"/webhooks", w.owner,
		map[string]any{"url": "https://example.com/hook", "events": []string{"ticket.transferred"}})
	if r.Status != 201 {
		t.Fatalf("register ticket.transferred: %d %s", r.Status, r.Body)
	}
	_, buyerEmail, buyer := newUser(t, base)
	_, _, ts := rfBuy(t, w, buyer, 1)
	to := uniqEmail()
	tfTransferOK(t, base, buyer, ts[0].ID, to)

	out := ckQuery(t, `SELECT convert_from(payload, 'UTF8') FROM webhook_events WHERE org_id = $1 AND type = 'ticket.transferred'`, w.orgID)
	lines := strings.Split(out, "\n")
	if out == "" || len(lines) != 1 {
		t.Fatalf("want exactly one ticket.transferred outbox row, got %q", out)
	}
	if strings.Contains(lines[0], `"code"`) || strings.Contains(lines[0], ts[0].Code) {
		t.Fatalf("a code in the webhook: %s", lines[0])
	}
	var p struct {
		Type string `json:"type"`
		Data struct {
			Ticket    map[string]any `json:"ticket"`
			FromEmail string         `json:"from_email"`
			ToEmail   string         `json:"to_email"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &p); err != nil {
		t.Fatalf("payload %s: %v", lines[0], err)
	}
	d := p.Data
	if p.Type != "ticket.transferred" || d.FromEmail != buyerEmail || d.ToEmail != to || d.Ticket["id"] != ts[0].ID ||
		d.Ticket["holder_email"] != to || d.Ticket["transfer_count"] != float64(1) {
		t.Fatalf("payload %s", lines[0])
	}
}

// "Refunds still go to the order's buyer, and work as before. A transferred ticket that is
// refunded becomes void for its new holder."
func TestRefundOfATransferredTicket(t *testing.T) {
	base := baseURL(t)
	w := tfWorld(t, base)
	buyerID, _, buyer := newUser(t, base)
	_, toEmail, recipient := newUser(t, base)
	orderID, total, ts := rfBuy(t, w, buyer, 1)
	tfTransferOK(t, base, buyer, ts[0].ID, toEmail)
	refund, order := rfRefundOK(t, w, orderID, []string{ts[0].ID})
	if int64(refund["amount_cents"].(float64)) != total || order["status"] != "refunded" || order["user_id"] != buyerID {
		t.Fatalf("refund %v order %v", refund, order)
	}
	if tk := tfTicket(t, base, recipient, ts[0].ID); tk["status"] != "void" {
		t.Fatalf("the new holder's ticket after the refund: %v", tk)
	}
	tfTransferErr(t, base, recipient, ts[0].ID, tfTo(uniqEmail()), 409, "ticket_void")
}

// tfWasValid checks that a winning transfer moved a valid ticket: a transfer that ran over
// a check-in or a refund without waiting for it would return the ticket checked in or void.
func tfWasValid(t *testing.T, round int, r resp) {
	t.Helper()
	if tk := r.json(t)["ticket"].(map[string]any); tk["status"] != "valid" || tk["transfer_count"] != float64(1) {
		t.Fatalf("round %d: the transfer moved a ticket that was not valid: %v", round, tk)
	}
}

// tfRounds tickets race in parallel in each race test.
const tfRounds = 12

// "Transfer and check-in with the old code: either the ticket is checked in and the
// transfer gets 409 ticket_checked_in, or the ticket is transferred and the check-in gets
// 404." Never a 500.
func TestTransferRaceCheckIn(t *testing.T) {
	base := baseURL(t)
	w := tfWorld(t, base)
	_, _, buyer := newUser(t, base)
	_, toEmail, recipient := newUser(t, base)
	_, _, ts := rfBuy(t, w, buyer, tfRounds)
	rs, errs := ordParallel(2*tfRounds, func(i int) (resp, error) {
		if i%2 == 0 {
			return tfTransfer(base, buyer, ts[i/2].ID, tfTo(toEmail))
		}
		return tfCheckIn(w, ts[i/2].Code)
	})
	transfers, checkins := 0, 0
	for k := range tfRounds {
		tr, ci := rs[2*k], rs[2*k+1]
		if errs[2*k] != nil || errs[2*k+1] != nil {
			t.Fatalf("round %d: %v %v", k, errs[2*k], errs[2*k+1])
		}
		switch {
		case tr.Status == 200 && ci.Status == 404:
			transfers++
			tfWasValid(t, k, tr)
			expectErr(t, ci, 404, "not_found")
			if tk := tfTicket(t, base, recipient, ts[k].ID); tk["status"] != "valid" || tk["transfer_count"] != float64(1) {
				t.Fatalf("round %d: transfer won but ticket is %v", k, tk)
			}
		case ci.Status == 200 && tr.Status == 409:
			checkins++
			expectErr(t, tr, 409, "ticket_checked_in")
			if tk := tfTicket(t, base, buyer, ts[k].ID); tk["status"] != "checked_in" || tk["transfer_count"] != float64(0) {
				t.Fatalf("round %d: check-in won but ticket is %v", k, tk)
			}
		default:
			t.Fatalf("round %d: transfer %d %s / check-in %d %s", k, tr.Status, tr.Body, ci.Status, ci.Body)
		}
	}
	t.Logf("transfer won %d, check-in won %d", transfers, checkins)
}

// "Transfer and refund: either the ticket is void and the transfer gets 409 ticket_void, or
// the ticket is transferred and then refunded." Never a 500.
func TestTransferRaceRefund(t *testing.T) {
	base := baseURL(t)
	w := tfWorld(t, base)
	_, _, buyer := newUser(t, base)
	_, toEmail, recipient := newUser(t, base)
	orderIDs, tickets := make([]string, tfRounds), make([]rfTicket, tfRounds)
	for k := range tfRounds {
		var ts []rfTicket
		orderIDs[k], _, ts = rfBuy(t, w, buyer, 1)
		tickets[k] = ts[0]
	}
	rs, errs := ordParallel(2*tfRounds, func(i int) (resp, error) {
		if i%2 == 0 {
			// A refund does more work before it reaches the ticket than a transfer does, so
			// some transfers start a little later: both orders happen, some of them close.
			time.Sleep(time.Duration(i/2%4) * 25 * time.Millisecond)
			return tfTransfer(base, buyer, tickets[i/2].ID, tfTo(toEmail))
		}
		return rfRefund(base, w.owner, w.orgID, orderIDs[i/2], ordKey(), []string{tickets[i/2].ID})
	})
	transfers, refundsFirst := 0, 0
	for k := range tfRounds {
		tr, rf := rs[2*k], rs[2*k+1]
		if errs[2*k] != nil || errs[2*k+1] != nil {
			t.Fatalf("round %d: %v %v", k, errs[2*k], errs[2*k+1])
		}
		if rf.Status != 201 {
			t.Fatalf("round %d: refund %d %s", k, rf.Status, rf.Body)
		}
		switch tr.Status {
		case 200: // transferred, then refunded: void for its new holder
			transfers++
			tfWasValid(t, k, tr)
			if tk := tfTicket(t, base, recipient, tickets[k].ID); tk["status"] != "void" || tk["transfer_count"] != float64(1) {
				t.Fatalf("round %d: transferred then refunded, but ticket is %v", k, tk)
			}
		case 409:
			refundsFirst++
			expectErr(t, tr, 409, "ticket_void")
			if tk := tfTicket(t, base, buyer, tickets[k].ID); tk["status"] != "void" || tk["transfer_count"] != float64(0) {
				t.Fatalf("round %d: refund won but ticket is %v", k, tk)
			}
		default:
			t.Fatalf("round %d: transfer %d %s", k, tr.Status, tr.Body)
		}
	}
	t.Logf("transfer first %d, refund first %d", transfers, refundsFirst)
}

// "Two transfers of the same ticket: exactly one succeeds. The other gets 404, because its
// caller is no longer the holder." Ten at once, on several tickets. Never a 500.
func TestTransferRaceTransfer(t *testing.T) {
	base := baseURL(t)
	w := tfWorld(t, base)
	_, _, buyer := newUser(t, base)
	const tickets, each = 3, 10
	_, _, ts := rfBuy(t, w, buyer, tickets)
	to := make([]string, each)
	toTok := make([]string, each)
	for i := range each {
		_, to[i], toTok[i] = newUser(t, base)
	}
	rs, errs := ordParallel(tickets*each, func(i int) (resp, error) {
		return tfTransfer(base, buyer, ts[i/each].ID, tfTo(to[i%each]))
	})
	for k := range tickets {
		winner := -1
		for i := range each {
			r := rs[k*each+i]
			if errs[k*each+i] != nil {
				t.Fatal(errs[k*each+i])
			}
			switch r.Status {
			case 200:
				tfWasValid(t, k, r)
				if winner >= 0 {
					t.Fatalf("ticket %d: two transfers succeeded", k)
				}
				winner = i
			case 404:
				expectErr(t, r, 404, "not_found")
			default:
				t.Fatalf("ticket %d: %d %s", k, r.Status, r.Body)
			}
		}
		if winner < 0 {
			t.Fatalf("ticket %d: no transfer succeeded", k)
		}
		if tk := tfTicket(t, base, toTok[winner], ts[k].ID); tk["holder_email"] != to[winner] || tk["transfer_count"] != float64(1) {
			t.Fatalf("ticket %d: %v", k, tk)
		}
		for i := range each {
			if i != winner {
				if r := do(t, "GET", base+"/api/tickets/"+ts[k].ID, toTok[i], nil); r.Status != 404 {
					t.Fatalf("ticket %d: loser %d sees it: %d", k, i, r.Status)
				}
			}
		}
	}
}

// Wren, 2:15 PM: a transfer to an email with an account (matched without case, as
// holder_email is) gives the ticket that account's name; to an email with no account, the
// name is blank. The buyer's own name ("Test") never stays on a ticket they gave away.
func TestTransferTakesTheRecipientsName(t *testing.T) {
	base := baseURL(t)
	w := tfWorld(t, base)
	_, _, buyer := newUser(t, base)
	_, _, ts := rfBuy(t, w, buyer, 2)

	local, _, _ := strings.Cut(uniqEmail(), "@")
	name := "Holder " + local[4:]
	registered := strings.ToUpper(local[:4]) + local[4:] + "@Example.COM"
	r := do(t, "POST", base+"/api/auth/register", "", map[string]string{"email": registered, "password": password, "name": name})
	if r.Status != 201 {
		t.Fatalf("register: %d %s", r.Status, r.Body)
	}
	recipient := r.json(t)["token"].(string)
	sent := strings.ToLower(registered)
	nobody := uniqEmail()

	if got := tfTransferOK(t, base, buyer, ts[0].ID, sent); got["holder_name"] != name {
		t.Fatalf("transfer to an account: holder_name %v, want %q", got["holder_name"], name)
	}
	if tk := tfTicket(t, base, recipient, ts[0].ID); tk["holder_name"] != name || tk["holder_email"] != sent {
		t.Fatalf("new holder's view: %v", tk)
	}
	if got := tfTransferOK(t, base, buyer, ts[1].ID, nobody); got["holder_name"] != "" {
		t.Fatalf("transfer to no account: holder_name %v, want blank", got["holder_name"])
	}
	list := items(t, do(t, "GET", base+"/api/orgs/"+w.orgID+"/events/"+w.eventID+"/attendees", w.owner, nil))
	if a := tfByID(list, ts[0].ID); a["holder_name"] != name || a["holder_email"] != sent {
		t.Fatalf("attendee list, account: %v", a)
	}
	if a := tfByID(list, ts[1].ID); a["holder_name"] != "" || a["holder_email"] != nobody {
		t.Fatalf("attendee list, no account: %v", a)
	}
}
