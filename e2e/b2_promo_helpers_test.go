package e2e

// Helpers for the promo code tests (Addendum B, piece B2). Prefixed "pr" so they never
// clash with other pieces' helpers in this package.

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"testing"
)

// prPath is /api/orgs/{org}/events/{event}/promo-codes[/tail].
func prPath(w ordWorld, tail ...string) string {
	return "/api/orgs/" + w.orgID + "/events/" + w.eventID + "/promo-codes" + strings.Join(append([]string{""}, tail...), "/")
}

// prCode is a fresh code of 12 characters, lower case (the app returns it upper case).
func prCode() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return "pc-" + hex.EncodeToString(b)[:9]
}

// prBody is a valid create body: 10 percent off with a fresh code, overrides in over (nil
// deletes a key).
func prBody(over map[string]any) map[string]any {
	b := map[string]any{"code": prCode(), "discount_type": "percent", "discount_value": 10}
	for k, v := range over {
		if v == nil {
			delete(b, k)
		} else {
			b[k] = v
		}
	}
	return b
}

func prCreate(t *testing.T, w ordWorld, token string, body any) resp {
	t.Helper()
	return do(t, "POST", w.base+prPath(w), token, body)
}

// prMust creates a promo code as the owner and returns it.
func prMust(t *testing.T, w ordWorld, over map[string]any) map[string]any {
	t.Helper()
	r := prCreate(t, w, w.owner, prBody(over))
	if r.Status != 201 {
		t.Fatalf("create promo code: %d %s", r.Status, r.Body)
	}
	p, ok := r.json(t)["promo_code"].(map[string]any)
	if !ok {
		t.Fatalf("not {promo_code}: %s", r.Body)
	}
	return p
}

func prPatch(t *testing.T, w ordWorld, token, promoID string, body any) resp {
	t.Helper()
	return do(t, "PATCH", w.base+prPath(w, promoID), token, body)
}

// prList reads every promo code of w's event as the owner (one page of up to 100).
func prList(t *testing.T, w ordWorld) []map[string]any {
	t.Helper()
	items, _ := evItems(t, w.base, prPath(w)+"?limit=100", w.owner)
	return items
}

// prRedemptions reads one promo code's redemptions from the list route.
func prRedemptions(t *testing.T, w ordWorld, promoID string) int {
	t.Helper()
	for _, p := range prList(t, w) {
		if p["id"] == promoID {
			return int(p["redemptions"].(float64))
		}
	}
	t.Fatalf("promo code %s not listed", promoID)
	return 0
}

// prOrderBody is {"items": [{tt, qty}], "promo_code": code}.
func prOrderBody(ttID string, qty int, code any) map[string]any {
	b := ordItems(ttID, qty)
	b["promo_code"] = code
	return b
}

// prOrder places an order with a code under a fresh key. It never touches t.
func prOrder(w ordWorld, token, ttID string, qty int, code any) (resp, error) {
	return ordSend("POST", w.base+"/api/events/"+w.eventID+"/orders", token, ordKey(), prOrderBody(ttID, qty, code))
}

// prOrderOK places an order with a code and checks 201; it returns the order.
func prOrderOK(t *testing.T, w ordWorld, token string, code any) map[string]any {
	t.Helper()
	o, _ := ordCreated(t, ordPost(t, w.base, token, w.eventID, ordKey(), prOrderBody(w.ttID, 1, code)))
	return o
}

// prErrMessage is the message of an error body.
func prErrMessage(t *testing.T, r resp) string {
	t.Helper()
	e, _ := r.json(t)["error"].(map[string]any)
	m, _ := e["message"].(string)
	return m
}
