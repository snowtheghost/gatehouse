package payments

import "github.com/snowtheghost/gatehouse/internal/platform/apperr"

// The mock card rules (spec "Mock payments"). No SQL, no HTTP.

// The two cards the mock processor knows.
const (
	cardSucceeds = "4242424242424242"
	cardDeclined = "4000000000000002"
)

// Card is what a payment keeps of a card: its last four digits and whether the mock
// processor declines it. The full number is never kept, stored or logged (T10).
type Card struct {
	Last4    string
	Declined bool
}

// ParseCard reads the card_number of a pay request. Card 4242424242424242 succeeds and
// 4000000000000002 is declined; any other value (another string, a number, null, missing)
// is 400 invalid_card. The error message never repeats what was sent.
func ParseCard(v any) (Card, error) {
	s, _ := v.(string) // a non-string becomes "", which is no known card
	switch s {
	case cardSucceeds:
		return Card{Last4: s[len(s)-4:]}, nil
	case cardDeclined:
		return Card{Last4: s[len(s)-4:], Declined: true}, nil
	}
	return Card{}, apperr.New(apperr.InvalidCard, "card_number is not a valid card")
}
