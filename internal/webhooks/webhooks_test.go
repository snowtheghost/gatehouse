package webhooks

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStripCodesRemovesEveryCodeField(t *testing.T) {
	type ticket struct {
		ID   string `json:"id"`
		Code string `json:"code"`
	}
	in := map[string]any{
		"order":   map[string]any{"id": "ord_1", "code": "TOP"},
		"tickets": []ticket{{"tkt_1", "SECRETCODE1"}, {"tkt_2", "SECRETCODE2"}},
		"nested":  map[string]any{"deep": []any{map[string]any{"code": "X", "keep": 1}}},
	}
	out, err := StripCodes(in)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), `"code"`) || strings.Contains(string(b), "SECRETCODE") {
		t.Fatalf("code leaked: %s", b)
	}
	if !strings.Contains(string(b), `"tkt_2"`) || !strings.Contains(string(b), `"keep":1`) {
		t.Fatalf("other fields lost: %s", b)
	}
}
