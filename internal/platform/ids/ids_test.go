package ids

import (
	"regexp"
	"testing"
)

func TestNewIsPrefixedRandomAndPlausible(t *testing.T) {
	re := regexp.MustCompile(`^usr_[a-z2-7]{26}$`)
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := New(User)
		if !re.MatchString(id) {
			t.Fatalf("bad id %q", id)
		}
		if !Plausible(id) {
			t.Fatalf("own id not plausible: %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate id %q", id)
		}
		seen[id] = true
	}
}

func TestTicketCodeHas128Bits(t *testing.T) {
	// 26 base32 chars = 130 bits of encoding over 128 random bits.
	if c := TicketCode(); !regexp.MustCompile(`^[A-Z2-7]{26}$`).MatchString(c) {
		t.Fatalf("bad code %q", c)
	}
	if TicketCode() == TicketCode() {
		t.Fatal("codes repeat")
	}
}

func TestTokenIs32Bytes(t *testing.T) {
	if n := len(Token()); n != 43 {
		t.Fatalf("token length %d, want 43", n)
	}
}

func TestPlausibleRejectsJunk(t *testing.T) {
	for _, s := range []string{"", "a\x00b", "../x", "USR_ABC", "x y", string(make([]byte, 65))} {
		if Plausible(s) {
			t.Errorf("Plausible(%q) = true", s)
		}
	}
}
