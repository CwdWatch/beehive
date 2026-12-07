package agent

import (
	"encoding/json"
	"testing"
)

func TestUsageCostIntegralWireFormat(t *testing.T) {
	cost := UsageCost{Input: 0, Output: 1, CacheRead: -2, CacheWrite: 9007199254740991, Total: 1.25}
	got, err := json.Marshal(cost)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"input":0,"output":1,"cacheRead":-2,"cacheWrite":9007199254740991,"total":1.25}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestUsageCostFloatWireFormat(t *testing.T) {
	cost := UsageCost{Input: 1e-6, Output: 1e16, CacheRead: 1e-5, CacheWrite: 1e15, Total: 1.25}
	got, err := json.Marshal(cost)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"input":1e-6,"output":1e+16,"cacheRead":0.00001,"cacheWrite":1000000000000000,"total":1.25}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestAgentMessageUsesRustTaggedWireShape(t *testing.T) {
	message := AgentMessage{Assistant: &AssistantMessage{
		Content: []AssistantContent{}, API: "messages", Provider: "provider", Model: "model",
		Usage: ZeroUsage(), StopReason: StopReasonStop,
	}}
	encoded, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	var role, api string
	if err := json.Unmarshal(wire["role"], &role); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(wire["api"], &api); err != nil {
		t.Fatal(err)
	}
	if role != "assistant" || api != "messages" {
		t.Fatalf("wire role/api = %q/%q: %s", role, api, encoded)
	}
	var usage map[string]json.RawMessage
	if err := json.Unmarshal(wire["usage"], &usage); err != nil {
		t.Fatal(err)
	}
	if _, ok := usage["input"]; !ok {
		t.Fatalf("usage lacks lowercase input: %s", wire["usage"])
	}
	if _, ok := usage["Input"]; ok {
		t.Fatalf("usage has non-Rust Input key: %s", wire["usage"])
	}
	var decoded AgentMessage
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Assistant == nil || decoded.RoleName() != "assistant" || decoded.Assistant.API != "messages" {
		t.Fatalf("round trip = %#v", decoded)
	}
}

func TestAgentMessageCustomPayloadIsFlattened(t *testing.T) {
	message := AgentMessage{Role: "customTask", Payload: map[string]any{"taskId": "id", "timestamp": int64(42)}}
	encoded, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	var decoded AgentMessage
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.RoleName() != "customTask" || decoded.Timestamp != 42 || decoded.Payload["taskId"] != "id" {
		t.Fatalf("round trip = %#v", decoded)
	}
}
