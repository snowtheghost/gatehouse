package orgs

import (
	"errors"
	"strings"
	"testing"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

func code(err error) string {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

func TestNewOrgValidatesSlugAndName(t *testing.T) {
	for _, slug := range []string{"abc", "a-1", strings.Repeat("z", 40), "---", "123"} {
		if _, _, err := NewOrg("Acme", slug); err != nil {
			t.Errorf("slug %q rejected: %v", slug, err)
		}
	}
	for _, slug := range []string{"", "ab", strings.Repeat("z", 41), "Abc", "a_b", "a b", " abc", "abc\n", "é-a", "a.b"} {
		if _, _, err := NewOrg("Acme", slug); code(err) != apperr.Validation {
			t.Errorf("slug %q: got %v, want validation_error", slug, err)
		}
	}
	for _, name := range []string{"", "   ", strings.Repeat("n", MaxNameChars+1)} {
		if _, _, err := NewOrg(name, "abc"); code(err) != apperr.Validation {
			t.Errorf("name %q: got %v, want validation_error", name, err)
		}
	}
	name, slug, err := NewOrg("  Acme  ", "abc")
	if err != nil || name != "Acme" || slug != "abc" {
		t.Fatalf("got %q %q %v", name, slug, err)
	}
}

func TestParseRole(t *testing.T) {
	for _, s := range []string{"owner", "staff"} {
		if r, err := ParseRole(s); err != nil || string(r) != s {
			t.Errorf("%q: %v", s, err)
		}
	}
	for _, s := range []string{"", "Owner", "admin", "attendee", " staff"} {
		if _, err := ParseRole(s); code(err) != apperr.Validation {
			t.Errorf("%q: got %v, want validation_error", s, err)
		}
	}
}

func TestOwnerRemains(t *testing.T) {
	const none Role = ""
	cases := []struct {
		name     string
		owners   []string // locked owner rows
		target   string
		from, to Role
		ok       bool
	}{
		{"demote last owner", []string{"a"}, "a", Owner, Staff, false},
		{"remove last owner", []string{"a"}, "a", Owner, none, false},
		{"demote one of two", []string{"a", "b"}, "a", Owner, Staff, true},
		{"remove one of two", []string{"a", "b"}, "b", Owner, none, true},
		{"owner to owner", []string{"a"}, "a", Owner, Owner, true},
		{"staff changes", []string{"a"}, "s", Staff, Owner, true},
		{"staff removed", []string{"a"}, "s", Staff, none, true},
		// target promoted after the owner rows were locked: it is not in the locked set, and
		// the locked owners still remain
		{"target not in locked set", []string{"a"}, "b", Owner, Staff, true},
		{"no locked owners at all", nil, "b", Owner, Staff, false},
	}
	for _, tc := range cases {
		err := ownerRemains(tc.owners, tc.target, tc.from, tc.to)
		if tc.ok && err != nil || !tc.ok && code(err) != apperr.LastOwner {
			t.Errorf("%s: got %v", tc.name, err)
		}
	}
}
