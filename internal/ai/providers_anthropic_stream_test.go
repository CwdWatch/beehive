package ai

import (
	"encoding/json"
	"testing"
)

func TestParseAnthropicPartialJSON(t *testing.T) {
	for _, raw := range []string{`{"nested":[1,2`, `{"text":"unfinished`, `{"value":1,`} {
		got, ok := parseAnthropicPartialJSON(raw)
		if !ok || !json.Valid(got) {
			t.Fatalf("parseAnthropicPartialJSON(%q) = %q, %v", raw, got, ok)
		}
	}
	if _, ok := parseAnthropicPartialJSON(`{"nested":[}`); ok {
		t.Fatal("accepted mismatched JSON delimiters")
	}
}
