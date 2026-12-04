package daemon

import (
	"encoding/json"
	"testing"
)

func TestRedactProviderBlockDetails(t *testing.T) {
	var reply map[string]any
	if err := json.Unmarshal([]byte(`{"messages":[{"message":{"diagnostics":[{"type":"provider_stream_failure","error":{"message":"flagged"},"details":{"kind":"safety","message":"flagged","raw":"...","blockedText":"partial"}},{"type":"provider_stream_failure","error":{"message":"overloaded"},"details":{"kind":"overloaded","raw":"x"}}]}}]}`), &reply); err != nil {
		t.Fatal(err)
	}
	RedactProviderBlockDetails(reply)
	diagnostics := reply["messages"].([]any)[0].(map[string]any)["message"].(map[string]any)["diagnostics"].([]any)
	got := diagnostics[0].(map[string]any)
	if _, ok := got["error"]; ok {
		t.Fatal("provider error was not redacted")
	}
	if len(got["details"].(map[string]any)) != 1 || got["details"].(map[string]any)["kind"] != "safety" {
		t.Fatalf("details = %#v", got["details"])
	}
	if _, ok := diagnostics[1].(map[string]any)["error"]; !ok {
		t.Fatal("non-block diagnostic error was redacted")
	}
}

func TestRedactContextProviderBlockDetails(t *testing.T) {
	reply := map[string]any{"context": map[string]any{"messages": []any{map[string]any{"diagnostics": []any{map[string]any{"details": map[string]any{"kind": "refusal", "raw": "secret"}}}}}}}
	RedactContextProviderBlockDetails(reply)
	d := reply["context"].(map[string]any)["messages"].([]any)[0].(map[string]any)["diagnostics"].([]any)[0].(map[string]any)
	if len(d["details"].(map[string]any)) != 1 || d["details"].(map[string]any)["kind"] != "refusal" {
		t.Fatalf("details = %#v", d["details"])
	}
}
