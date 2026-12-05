// Package ids makes opaque, unguessable identifiers, ticket codes and tokens.
package ids

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
)

// Prefixes for each kind of object. The prefix only helps humans read logs;
// clients must treat ids as opaque.
const (
	User      = "usr"
	Org       = "org"
	Event     = "evt"
	TicketTyp = "tt"
	Order     = "ord"
	Ticket    = "tkt"
	Refund    = "rfd"
	Ledger    = "led"
	Webhook   = "wh"
	WebhookEv = "whe"
	Delivery  = "dlv"
	Promo     = "prm" // Addendum B
)

// New returns prefix + "_" + 26 lowercase base32 characters (128 random bits).
func New(prefix string) string {
	return prefix + "_" + strings.ToLower(rand.Text())
}

// TicketCode returns a ticket code with 128 random bits (26 uppercase base32 characters).
func TicketCode() string { return rand.Text() }

// Token returns a bearer token: 32 random bytes, base64url without padding.
func Token() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails (crypto/rand panics on failure since Go 1.24)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Secret returns n random bytes.
func Secret(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

// Plausible reports whether s could be an id we issued: 1-64 characters of [a-z0-9_].
// Scoped loaders call it before querying, so junk from a URL path never reaches SQL.
func Plausible(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}
