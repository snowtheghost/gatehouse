// Package orgs is organizations and memberships. MemberRole is the membership check the
// pipeline runs on every /api/orgs/{orgId}/... route; the rest is the org and member routes.
package orgs

import (
	"strings"
	"unicode/utf8"

	"github.com/snowtheghost/gatehouse/internal/identity"
	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
)

// Role is a member's role in an org.
type Role string

const (
	Owner Role = "owner"
	Staff Role = "staff"
)

// Org is the public organization object.
type Org struct {
	Seq       int64      `json:"-"`
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Slug      string     `json:"slug"`
	CreatedAt clock.Time `json:"created_at"`
}

// MyOrg is an item of GET /api/orgs: the org plus the caller's role in it.
type MyOrg struct {
	Org
	Role Role `json:"role"`
}

// Member is {user, role}.
type Member struct {
	Seq  int64         `json:"-"`
	User identity.User `json:"user"`
	Role Role          `json:"role"`
}

const (
	MinSlugChars = 3
	MaxSlugChars = 40
	MaxNameChars = 200
)

// NewOrg validates a new org: the name is trimmed and 1 to 200 characters; the slug is
// taken exactly as sent and must be 3 to 40 lowercase letters, digits and hyphens.
func NewOrg(name, slug string) (string, string, error) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n < 1 || n > MaxNameChars {
		return "", "", apperr.Invalid("name must be 1 to %d characters", MaxNameChars)
	}
	if !validSlug(slug) {
		return "", "", apperr.Invalid("slug must be %d to %d lowercase letters, digits and hyphens", MinSlugChars, MaxSlugChars)
	}
	return name, slug, nil
}

func validSlug(s string) bool {
	if len(s) < MinSlugChars || len(s) > MaxSlugChars {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// ParseRole accepts exactly "owner" or "staff".
func ParseRole(s string) (Role, error) {
	if r := Role(s); r == Owner || r == Staff {
		return r, nil
	}
	return "", apperr.Invalid("role must be owner or staff")
}

// ownerRemains is the last-owner rule. lockedOwners are the org's owner rows, locked by
// the caller until its transaction ends, so none of them can stop being an owner before
// it commits. Moving target from role `from` to `to` ("" = removed) is allowed only if a
// locked owner other than target stays.
func ownerRemains(lockedOwners []string, target string, from, to Role) error {
	if from != Owner || to == Owner {
		return nil
	}
	for _, id := range lockedOwners {
		if id != target {
			return nil
		}
	}
	return apperr.New(apperr.LastOwner, "an org must always have at least one owner")
}
