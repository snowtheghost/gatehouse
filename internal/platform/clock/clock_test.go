package clock

import (
	"encoding/json"
	"testing"
	"time"
)

func TestFormatIsUTCMillisZ(t *testing.T) {
	loc, _ := time.LoadLocation("America/Toronto")
	in := time.Date(2027, 3, 14, 10, 0, 0, 123456789, loc)
	if got := Format(in); got != "2027-03-14T14:00:00.123Z" {
		t.Fatalf("got %s", got)
	}
}

func TestTimeJSON(t *testing.T) {
	type s struct {
		A Time  `json:"a"`
		B *Time `json:"b"`
	}
	b, _ := json.Marshal(s{A: T(time.Date(2026, 12, 5, 10, 45, 0, 0, time.UTC))})
	if string(b) != `{"a":"2026-12-05T10:45:00.000Z","b":null}` {
		t.Fatalf("got %s", b)
	}
}
