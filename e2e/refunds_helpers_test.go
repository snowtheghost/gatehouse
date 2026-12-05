package e2e

// Helpers for the refund and ledger tests (piece 6). Prefixed "rf" so they never clash with
// other pieces' helpers in this package. Orders are placed and paid through the API.

import (
	"fmt"
	"testing"
)

const rfCard = "4242424242424242"

type rfTicket struct {
	ID, Code, Status string
	Price            int64
}

// rfPay pays orderID through POST /api/orders/{id}/pay with the good card. It never touches
// t, so it is safe from many goroutines.
func rfPay(base, buyer, orderID string) error {
	r, err := ordSend("POST", base+"/api/orders/"+orderID+"/pay", buyer, "", map[string]any{"card_number": rfCard})
	if err == nil && r.Status != 200 {
		err = fmt.Errorf("pay %s: %d %s", orderID, r.Status, r.Body)
	}
	return err
}

// rfBuy places buyer's order for qty tickets of w's ticket type, pays it and returns the
// order id, its total and its tickets.
func rfBuy(t *testing.T, w ordWorld, buyer string, qty int) (string, int64, []rfTicket) {
	t.Helper()
	o, _ := ordCreated(t, ordPost(t, w.base, buyer, w.eventID, ordKey(), ordItems(w.ttID, qty)))
	id := o["id"].(string)
	if err := rfPay(w.base, buyer, id); err != nil {
		t.Fatal(err)
	}
	return id, int64(o["total_cents"].(float64)), rfTickets(t, w.base, buyer, id)
}

// rfTickets reads an order's tickets through GET /api/orders/{id}.
func rfTickets(t *testing.T, base, token, orderID string) []rfTicket {
	t.Helper()
	var out []rfTicket
	for _, x := range ordGet(t, base, "/api/orders/"+orderID, token)["tickets"].([]any) {
		m := x.(map[string]any)
		out = append(out, rfTicket{ID: m["id"].(string), Code: m["code"].(string), Status: m["status"].(string),
			Price: int64(m["price_paid_cents"].(float64))})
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
