package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestContextMessageDefaultsPreserveFieldOrderAndToolState(t *testing.T) {
	raw := json.RawMessage(`{"role":"assistant","content":[{"type":"toolCall"}],"custom":"kept"}`)
	got := string(ContextMessageDefaults(raw, map[string]any{"api": "openai-completions", "provider": "openai", "id": "gpt-test"}, 42))
	if !strings.HasPrefix(got, `{"role":"assistant","content":[{"type":"toolCall"}],"custom":"kept","timestamp":42`) {
		t.Fatalf("existing fields/order changed: %s", got)
	}
	var value map[string]any
	if err := json.Unmarshal([]byte(got), &value); err != nil {
		t.Fatal(err)
	}
	if value["stopReason"] != "toolUse" || value["model"] != "gpt-test" {
		t.Fatalf("defaults: %#v", value)
	}
}
