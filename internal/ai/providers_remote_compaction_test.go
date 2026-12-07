package ai

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRemoteCompactionEmptyRequestIDTakesPrecedence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("request-id", "")
		w.Header().Set("x-request-id", "fallback")
		_, _ = io.WriteString(w, `{}`)
	}))
	defer server.Close()

	_, requestID, err := postCompactionJSON(&Model{}, server.URL, nil, map[string]any{}, StreamOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if requestID == nil || *requestID != "" {
		t.Fatalf("request ID = %v, want present empty string", requestID)
	}
}

func TestOpenAIRemoteCompactionRequestAndReply(t *testing.T) {
	var got map[string]json.RawMessage
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("request-id", "req-1")
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"compaction\",\"opaque\":\"x\",\"text\":\"雪 <&>  \",\"nested\":{\"number\":9007199254740993}}}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":7,\"output_tokens\":3}}}\n\n")
	}))
	defer server.Close()
	model := &Model{ID: "gpt-5", Api: APIOpenAIResponses, Provider: "openai", BaseURL: server.URL + "/v1"}
	apiKey := "secret"
	var hookCalled bool
	options := &StreamOptions{APIKey: &apiKey, OnPayload: func(raw json.RawMessage, _ *Model) *json.RawMessage {
		hookCalled = true
		var payload map[string]any
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatal(err)
		}
		payload["hook"] = true
		updated, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		updatedRaw := json.RawMessage(updated)
		return &updatedRaw
	}}
	output, err := CompactRemote(model, &Context{}, options, nil)
	if err != nil {
		t.Fatal(err)
	}
	var input []map[string]any
	if err := json.Unmarshal(got["input"], &input); err != nil {
		t.Fatal(err)
	}
	if len(input) != 1 || input[0]["type"] != "compaction_trigger" {
		t.Fatalf("input = %#v", input)
	}
	var hook bool
	if err := json.Unmarshal(got["hook"], &hook); err != nil || !hook || !hookCalled {
		t.Fatalf("payload hook value = %v, called = %v", hook, hookCalled)
	}
	if output.RequestID == nil || *output.RequestID != "req-1" || output.Usage.Input != 7 || output.Usage.Output != 3 {
		t.Fatalf("output = %#v", output)
	}
	if !strings.Contains(string(output.Payload), `"opaque":"x"`) || !strings.Contains(string(output.Payload), `"number":9007199254740993`) || !strings.Contains(string(output.Payload), `"text":"雪 <&>  "`) || output.Summary != nil {
		t.Fatalf("payload/summary = %s / %#v", output.Payload, output.Summary)
	}
}

func TestAnthropicRemoteCompactionRequestAndReply(t *testing.T) {
	var got map[string]json.RawMessage
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("x-request-id", "req-a")
		_, _ = io.WriteString(w, `{"stop_reason":"compaction","content":[{"type":"compaction","content":"summary","signature":"signed"}],"usage":{"iterations":[{"input_tokens":5,"output_tokens":2,"cache_read_input_tokens":3,"cache_creation_input_tokens":4}]}}`)
	}))
	defer server.Close()
	model := &Model{ID: "claude-opus", Api: APIAnthropicMessages, Provider: "anthropic", BaseURL: server.URL}
	apiKey := "secret"
	instruction := "keep names"
	output, err := CompactRemote(model, &Context{}, &StreamOptions{APIKey: &apiKey}, &instruction)
	if err != nil {
		t.Fatal(err)
	}
	var compaction map[string]any
	if err := json.Unmarshal(got["compaction"], &compaction); err != nil {
		t.Fatal(err)
	}
	if compaction["type"] != "summarize" || compaction["instructions"] != instruction {
		t.Fatalf("compaction = %#v", compaction)
	}
	if _, ok := got["stream"]; ok {
		t.Fatalf("stream field present: %s", got["stream"])
	}
	if output.Summary == nil || *output.Summary != "summary" || output.RequestID == nil || *output.RequestID != "req-a" {
		t.Fatalf("output = %#v", output)
	}
	if output.Usage.Input != 5 || output.Usage.Output != 2 || output.Usage.CacheRead != 3 || output.Usage.CacheWrite != 4 {
		t.Fatalf("usage = %#v", output.Usage)
	}
}
