package e2e

// Helpers for the refund and ledger tests (piece 6). Prefixed "rf" so they never clash with
// other pieces' helpers in this package. Orders are placed through the API and paid through
// POST /api/orders/{id}/pay (piece 5); while that route is not on main they are paid with
// rfPaySQL, which does in the database what a payment does.

import (
	"strings"
	"testing"
)

const rfCard = "4242424242424242"

type rfTicket struct {
	ID, Code, Status string
	Price            int64
}

// rfPayRoute pays orderID through the pay route. It reports false when the route does not
// exist yet (piece 5 not on main). It never touches t, so it is safe from many goroutines.
func rfPayRoute(base, buyer, orderID string) (bool, error) {
	r, err := ordSend("POST", base+"/api/orders/"+orderID+"/pay", buyer, "", map[string]any{"card_number": rfCard})
	if err != nil {
		return false, err
	}
	if r.Status == 404 && strings.Contains(string(r.Body), "route not found") {
		return false, nil
	}
	if r.Status != 200 {
		return false, &rfStatusErr{r}
	}
	return true, nil
}

type rfStatusErr struct{ r resp }

func (e *rfStatusErr) Error() string { return "pay: " + string(e.r.Body) }

// rfPaySQL does what a successful payment does, in one transaction: pending -> paid, one
// valid ticket per unit at its line's price, held -> sold, one payment ledger entry for the
// total. Test-only, for as long as the pay route is not on main.
func rfPaySQL(t *testing.T, orderID string) {
	t.Helper()
	evSQL(t, `BEGIN;
UPDATE orders SET status = 'paid', paid_at = now(), card_last4 = '4242' WHERE id = $1 AND status = 'pending';
INSERT INTO tickets (id, code, org_id, event_id, ticket_type_id, order_id, holder_email, holder_name, price_cents)
	SELECT 'tkt_' || substr(md5(random()::text || clock_timestamp()::text), 1, 26),
		upper(md5(random()::text) || md5(random()::text)), o.org_id, o.event_id, i.ticket_type_id, o.id,
		u.email, u.name, i.unit_price_cents
	FROM orders o JOIN order_items i ON i.order_id = o.id JOIN users u ON u.id = o.user_id
		CROSS JOIN LATERAL generate_series(1, i.quantity)
	WHERE o.id = $1;
UPDATE ticket_types t SET held = t.held - i.quantity, sold = t.sold + i.quantity
	FROM order_items i WHERE i.order_id = $1 AND t.id = i.ticket_type_id;
INSERT INTO ledger (id, org_id, order_id, type, amount_cents)
	SELECT 'led_' || substr(md5(random()::text || clock_timestamp()::text), 1, 26), org_id, id, 'payment', total_cents
	FROM orders WHERE id = $1;
COMMIT;`, orderID)
}

// rfPay pays buyer's pending order: the pay route when it exists, else rfPaySQL.
func rfPay(t *testing.T, base, buyer, orderID string) {
	t.Helper()
	ok, err := rfPayRoute(base, buyer, orderID)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		rfPaySQL(t, orderID)
	}
}

// rfBuy places buyer's order for qty tickets of w's ticket type, pays it and returns the
// order id, its total and its tickets.
func rfBuy(t *testing.T, w ordWorld, buyer string, qty int) (string, int64, []rfTicket) {
	t.Helper()
	o, _ := ordCreated(t, ordPost(t, w.base, buyer, w.eventID, ordKey(), ordItems(w.ttID, qty)))
	id := o["id"].(string)
	rfPay(t, w.base, buyer, id)
	return id, int64(o["total_cents"].(float64)), rfTickets(t, w.base, buyer, id)
}

// rfTickets reads an order's tickets through GET /api/orders/{id}.
func rfTickets(t *testing.T, base, token, orderID string) []rfTicket {
	t.Helper()
	var out []rfTicket
	for _, x := range ordGet(t, base, "/api/orders/"+orderID, token)["tickets"].([]any) {
		m := x.(map[string]any)
		out = append(out, rfTicket{ID: m["id"].(string), Code: m["code"].(string), Status: m["status"].(string),
			Price: int64(m["price_cents"].(float64))})
	}
	return out
}

func rfOrderStatus(t *testing.T, base, token, orderID string) string {
	t.Helper()
	return ordGet(t, base, "/api/orders/"+orderID, token)["order"].(map[string]any)["status"].(string)
}

func rfIDs(ts ...rfTicket) []string {
	out := make([]string, len(ts))
	for i, x := range ts {
		out[i] = x.ID
	}
	return out
}

// rfRefund is POST /api/orgs/{org}/orders/{order}/refunds. It never touches t.
func rfRefund(base, token, orgID, orderID, key string, ticketIDs []string) (resp, error) {
	return ordSend("POST", base+"/api/orgs/"+orgID+"/orders/"+orderID+"/refunds", token, key,
		map[string]any{"ticket_ids": ticketIDs})
}

// rfRefundOK refunds and checks 201 {refund, order}.
func rfRefundOK(t *testing.T, w ordWorld, orderID string, ticketIDs []string) (refund, order map[string]any) {
	t.Helper()
	r, err := rfRefund(w.base, w.owner, w.orgID, orderID, ordKey(), ticketIDs)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != 201 {
		t.Fatalf("refund: %d %s", r.Status, r.Body)
	}
	m := r.json(t)
	refund, ok := m["refund"].(map[string]any)
	order, ok2 := m["order"].(map[string]any)
	if !ok || !ok2 {
		t.Fatalf("not {refund, order}: %s", r.Body)
	}
	return refund, order
}

// rfRefundErr refunds with a fresh key and checks the error.
func rfRefundErr(t *testing.T, w ordWorld, token, orderID string, ticketIDs []string, status int, code string) {
	t.Helper()
	r, err := rfRefund(w.base, token, w.orgID, orderID, ordKey(), ticketIDs)
	if err != nil {
		t.Fatal(err)
	}
	expectErr(t, r, status, code)
}

// rfLedger is one page of GET /api/orgs/{org}/ledger (query is "" or "?limit=...").
func rfLedger(t *testing.T, base, token, orgID, query string) (items []map[string]any, next string, summary map[string]any) {
	t.Helper()
	m := ordGet(t, base, "/api/orgs/"+orgID+"/ledger"+query, token)
	for _, x := range m["items"].([]any) {
		items = append(items, x.(map[string]any))
	}
	next, _ = m["next_cursor"].(string)
	summary, ok := m["summary"].(map[string]any)
	if !ok {
		t.Fatalf("no summary: %v", m)
	}
	return items, next, summary
}

// rfSummary returns {gross, refunded, net} from a summary object.
func rfSummary(s map[string]any) [3]int64 {
	return [3]int64{int64(s["gross_cents"].(float64)), int64(s["refunded_cents"].(float64)), int64(s["net_cents"].(float64))}
}
