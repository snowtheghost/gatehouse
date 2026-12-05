package idem

import (
	"bytes"
	"strings"
	"testing"
)

func TestValidKey(t *testing.T) {
	for k, want := range map[string]bool{
		"a": true, "order-1 ~!": true, strings.Repeat("x", 255): true,
		"": false, strings.Repeat("x", 256): false, "tab\there": false, "é": false, "nul\x00": false, "del\x7f": false,
	} {
		if got := ValidKey(k); got != want {
			t.Errorf("ValidKey(%q) = %v", k, got)
		}
	}
}

func TestHashStable(t *testing.T) {
	type line struct {
		TT string
		Q  int
	}
	a := Hash([]line{{"tt_a", 2}})
	if !bytes.Equal(a, Hash([]line{{"tt_a", 2}})) || bytes.Equal(a, Hash([]line{{"tt_a", 3}})) {
		t.Fatal("hash not stable or not distinct")
	}
}
