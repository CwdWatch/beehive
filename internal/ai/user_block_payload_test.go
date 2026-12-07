package ai

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestUserBlockPayloadForCanonicalOpaqueJSON(t *testing.T) {
	block := types.UserContentBlock{Raw: json.RawMessage(`{ "value": "<x>", "type": "custom" }`)}
	got := UserBlockPayloadFor(block)
	want := UserBlockPayload{Kind: "opaque", Opaque: `{"value":"<x>","type":"custom"}`}
	if got != want {
		t.Fatalf("UserBlockPayloadFor() = %#v, want %#v", got, want)
	}
}
