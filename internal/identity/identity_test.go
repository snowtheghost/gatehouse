package identity

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
)

func code(err error) string {
	if e, ok := err.(*apperr.Error); ok {
		return e.Code
	}
	return ""
}

func TestNewRegistration(t *testing.T) {
	email, _, name, err := NewRegistration("  Ann@Example.com ", "0123456789", " Ann ")
	if err != nil || email != "Ann@Example.com" || name != "Ann" {
		t.Fatalf("got %q %q %v", email, name, err)
	}
	// passwords are counted in characters, not bytes
	if _, _, _, err := NewRegistration("a@b.co", strings.Repeat("é", 10), "n"); err != nil {
		t.Fatalf("10 two-byte chars rejected: %v", err)
	}
	if _, _, _, err := NewRegistration("a@b.co", strings.Repeat("é", 1024), "n"); err != nil {
		t.Fatalf("1024 chars rejected: %v", err)
	}
	bad := [][3]string{
		{"a@b.co", "123456789", "n"},                       // 9 chars
		{"a@b.co", strings.Repeat("x", 1025), "n"},         // 1025 chars
		{"not-an-email", "0123456789", "n"},                //
		{"a@b", "0123456789", "n"},                         // no dot in domain
		{"a b@c.co", "0123456789", "n"},                    // space
		{"a@b.co", "0123456789", "   "},                    // blank name
		{"a@b.co", "0123456789", strings.Repeat("n", 201)}, // long name
		{strings.Repeat("a", 250) + "@b.co", "0123456789", "n"},
	}
	for _, b := range bad {
		if _, _, _, err := NewRegistration(b[0], b[1], b[2]); code(err) != apperr.Validation {
			t.Errorf("NewRegistration(%.20q, len %d, %.10q) = %v, want validation_error", b[0], len(b[1]), b[2], err)
		}
	}
}

func TestPasswordHashRoundTrip(t *testing.T) {
	h := HashPassword("correct horse battery")
	if !strings.HasPrefix(h, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("unexpected encoding %s", h)
	}
	if !VerifyPassword("correct horse battery", h) || VerifyPassword("wrong horse battery", h) {
		t.Fatal("verify wrong")
	}
	if HashPassword("x") == HashPassword("x") {
		t.Fatal("salt not random")
	}
	if VerifyPassword("x", "garbage") {
		t.Fatal("garbage hash verified")
	}
}

func TestUserJSONHasNoSecrets(t *testing.T) {
	b, _ := json.Marshal(User{Seq: 7, ID: "usr_x", Email: "a@b.co", Name: "A"})
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if len(m) != 4 || m["id"] == nil || m["email"] == nil || m["name"] == nil || m["created_at"] == nil {
		t.Fatalf("user JSON %s", b)
	}
}
