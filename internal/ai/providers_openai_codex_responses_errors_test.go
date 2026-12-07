package ai

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

func TestMapCodexTerminalEvents(t *testing.T) {
	event, err := MapCodexEvent(map[string]any{"type": "response.done", "response": map[string]any{"id": "resp", "status": "weird"}})
	if err != nil || !event.Done || event.Event["type"] != "response.completed" {
		t.Fatalf("mapped=%#v err=%v", event, err)
	}
	response := event.Event["response"].(map[string]any)
	if response["status"] != nil {
		t.Fatalf("unknown status not nulled: %#v", response)
	}
	event, err = MapCodexEvent(map[string]any{"type": "response.completed", "response": map[string]any{"status": 42}})
	if err != nil || !event.Done {
		t.Fatalf("mapped=%#v err=%v", event, err)
	}
	response = event.Event["response"].(map[string]any)
	if response["status"] != nil {
		t.Fatalf("non-string status not nulled: %#v", response)
	}
}
func TestMapNestedCodexAPIError(t *testing.T) {
	_, err := MapCodexEvent(map[string]any{"type": "error", "error": map[string]any{"code": "bad_request", "message": "bad"}})
	if err == nil || err.API == nil || err.API.Code == nil || *err.API.Code != "bad_request" || err.API.Message != "Codex error: bad" {
		t.Fatalf("unexpected error %#v", err)
	}
}

func TestMapNestedCodexErrorFallsBackToCodeWhenMessageMissing(t *testing.T) {
	_, err := MapCodexEvent(map[string]any{"type": "error", "error": map[string]any{"code": "bad_request"}})
	if err == nil || err.API == nil || err.API.Message != "Codex error: bad_request" {
		t.Fatalf("unexpected error %#v", err)
	}
}

func TestCodexUsageLimitRetrySaturatesEpochArithmetic(t *testing.T) {
	resetsAt := int64(math.MaxInt64)
	status := uint16(429)
	_, retry, matched := CodexUsageLimitMessage("usage_limit_reached", "", &resetsAt, &status, 0)
	if !matched || retry == nil || *retry != uint64(math.MaxInt64) {
		t.Fatalf("retry = %v, matched=%v; want saturated max int64", retry, matched)
	}
}

func TestMapCodexErrorUseNumberPreservesMetadata(t *testing.T) {
	decoder := json.NewDecoder(strings.NewReader(`{"type":"error","status_code":429,"error":{"code":"usage_limit_reached","resets_at":4102444800}}`))
	decoder.UseNumber()
	var event map[string]any
	if err := decoder.Decode(&event); err != nil {
		t.Fatal(err)
	}
	before := time.Now().UnixMilli()
	_, err := MapCodexEvent(event)
	after := time.Now().UnixMilli()
	if err == nil || err.API == nil || err.API.Status == nil || *err.API.Status != 429 || err.API.RetryAfterMS == nil {
		t.Fatalf("missing status or retry: %#v", err)
	}
	retry := *err.API.RetryAfterMS
	if retry < uint64(4102444800000-after) || retry > uint64(4102444800000-before) {
		t.Fatalf("unexpected retry: %d", retry)
	}
}
