package checkin

import (
	"errors"
	"testing"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

func code(err error) string {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	if err != nil {
		return "not an apperr: " + err.Error()
	}
	return ""
}

func TestValidateCode(t *testing.T) {
	if got := code(ValidateCode("")); got != apperr.Validation {
		t.Fatalf("empty code: %q", got)
	}
	if got := code(ValidateCode("ABC")); got != "" {
		t.Fatalf("code: %q", got)
	}
}

func TestMissExplainsWhyNoTicketWasCheckedIn(t *testing.T) {
	for _, tc := range []struct {
		status string
		found  bool
		want   string
	}{
		{"", false, apperr.NotFound},
		{"void", true, apperr.TicketVoid},
		{"checked_in", true, apperr.AlreadyCheckedIn},
	} {
		if got := code(Miss(tc.status, tc.found)); got != tc.want {
			t.Errorf("Miss(%q, %v) = %q, want %q", tc.status, tc.found, got, tc.want)
		}
	}
}

func TestSearchPatternMatchesLiterally(t *testing.T) {
	for q, want := range map[string]string{
		"ann":      `%ann%`,
		"%":        `%\%%`,
		"_":        `%\_%`,
		"100%_r":   `%100\%\_r%`,
		`a\b`:      `%a\\b%`,
		`\%`:       `%\\\%%`,
		"Ünïcödé ": `%Ünïcödé %`,
	} {
		if got := SearchPattern(q); got != want {
			t.Errorf("SearchPattern(%q) = %q, want %q", q, got, want)
		}
	}
}
