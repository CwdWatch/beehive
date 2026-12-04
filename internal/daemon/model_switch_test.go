package daemon

import (
	"encoding/json"
	"testing"
)

func TestParseThinkingLevelAndModelSelection(t *testing.T) {
	if got, err := ParseThinkingLevel("xhigh"); err != nil || got != "xhigh" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := ParseThinkingLevel("bogus"); err == nil {
		t.Fatal("expected invalid level error")
	}
	got, err := ParseModelSelectionPayload(json.RawMessage(`{"provider":"openai","modelId":"gpt"}`))
	if err != nil || got.Provider != "openai" || got.ModelID != "gpt" {
		t.Fatalf("got %#v, %v", got, err)
	}
}
