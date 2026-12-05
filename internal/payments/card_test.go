package payments

import (
	"errors"
	"strings"
	"testing"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

// "Card 4242424242424242 succeeds. Card 4000000000000002 returns 402 payment_declined, and
// the order stays pending. Any other value returns 400 invalid_card."
func TestParseCard(t *testing.T) {
	c, err := ParseCard("4242424242424242")
	if err != nil || c != (Card{Last4: "4242"}) {
		t.Fatalf("good card: %+v %v", c, err)
	}
	c, err = ParseCard("4000000000000002")
	if err != nil || c != (Card{Last4: "0002", Declined: true}) {
		t.Fatalf("declined card: %+v %v", c, err)
	}
	for _, bad := range []any{nil, "", "1234", "4242424242424241", "4242 4242 4242 4242", " 4242424242424242",
		"4242424242424242 ", "42424242424242424", 4242424242424242.0, true, []any{"4242424242424242"},
		map[string]any{"n": "4242424242424242"}} {
		_, err := ParseCard(bad)
		var ae *apperr.Error
		if !errors.As(err, &ae) || ae.Code != apperr.InvalidCard {
			t.Fatalf("%#v: %v, want invalid_card", bad, err)
		}
		if strings.Contains(ae.Message, "4242") {
			t.Fatalf("message repeats the card: %q", ae.Message)
		}
	}
}
