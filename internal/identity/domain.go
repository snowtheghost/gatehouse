// Package identity is users and sessions: register, login (with the rate limit),
// logout, the current user, and bearer-token authentication for every other route.
package identity

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
)

// User is the public user object. It never carries the password hash or tokens (T16).
type User struct {
	Seq       int64      `json:"-"`
	ID        string     `json:"id"`
	Email     string     `json:"email"`
	Name      string     `json:"name"`
	CreatedAt clock.Time `json:"created_at"`
}

const (
	MinPasswordChars = 10
	MaxPasswordChars = 1024
	MaxEmailBytes    = 254
	MaxNameChars     = 200
	TokenTTL         = 24 * time.Hour
	LoginWindow      = 60 * time.Second
	MaxLoginFailures = 10 // more than this many failures inside the window gets 429 (D5)
)

// NewRegistration validates and normalises a registration. Email and name are trimmed;
// the email keeps its case (comparison is case-insensitive in the store).
func NewRegistration(email, password, name string) (string, string, string, error) {
	email, name = strings.TrimSpace(email), strings.TrimSpace(name)
	if !ValidEmail(email) {
		return "", "", "", apperr.Invalid("email must be a valid email address")
	}
	if n := utf8.RuneCountInString(password); n < MinPasswordChars || n > MaxPasswordChars {
		return "", "", "", apperr.Invalid("password must be %d to %d characters", MinPasswordChars, MaxPasswordChars)
	}
	if n := utf8.RuneCountInString(name); n < 1 || n > MaxNameChars {
		return "", "", "", apperr.Invalid("name must be 1 to %d characters", MaxNameChars)
	}
	return email, password, name, nil
}

// ValidEmail is a deliberately simple check: one @, non-empty local part and domain,
// a dot in the domain, no spaces or control characters, at most 254 bytes.
func ValidEmail(e string) bool {
	if len(e) > MaxEmailBytes {
		return false
	}
	local, domain, ok := strings.Cut(e, "@")
	if !ok || local == "" || domain == "" || strings.Contains(domain, "@") || !strings.Contains(domain, ".") ||
		strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return false
	}
	for _, r := range e {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// LoginInput validates the shape of a login request: anything over the caps is 400; a
// well-formed but wrong email or password is a login failure (401), never a 400.
func LoginInput(email, password string) (string, error) {
	email = strings.TrimSpace(email)
	if email == "" || password == "" {
		return "", apperr.Invalid("email and password are required")
	}
	if len(email) > MaxEmailBytes || utf8.RuneCountInString(password) > MaxPasswordChars {
		return "", apperr.Invalid("email or password too long")
	}
	return email, nil
}

// ErrLoginFailed is the one answer for a wrong email or a wrong password (T8).
func ErrLoginFailed() error { return apperr.New(apperr.Unauthenticated, "invalid email or password") }

// ErrRateLimited is returned after too many failed logins for one email.
func ErrRateLimited() error {
	return apperr.New(apperr.RateLimited, "too many failed logins for this email; try again later")
}
