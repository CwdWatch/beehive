package ai

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestCompletionStreamDropRequiresFinishOrDone(t *testing.T) {
	s := NewOpenAICompletionStreamState()
	if _, err := s.HandleChunk(json.RawMessage(`{"choices":[{"delta":{"content":"partial"},"finish_reason":null}]}`)); err != nil {
		t.Fatal(err)
	}
	if err := OpenAICompletionStreamDropError(s); err == nil || err.Info.Kind != StreamFailureStreamDrop || !strings.Contains(err.Error(), "text block") {
		t.Fatalf("expected retryable text-block drop, got %#v", err)
	}
	if _, err := s.HandleChunk(json.RawMessage(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)); err != nil {
		t.Fatal(err)
	}
	if err := OpenAICompletionStreamDropError(s); err != nil {
		t.Fatalf("finish reason prevents drop classification: %v", err)
	}
}

func TestCompletionStreamDropClassificationByLastOpenBlock(t *testing.T) {
	cases := []struct{ name, chunk, detail string }{
		{"empty", `{}`, "before any response content"},
		{"thinking", `{"choices":[{"delta":{"reasoning_content":"partial"}}]}`, "inside a thinking block"},
		{"tool", `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{"}}]}}]}`, "inside a tool-call block"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := NewOpenAICompletionStreamState()
			if _, err := s.HandleChunk(json.RawMessage(tc.chunk)); err != nil {
				t.Fatal(err)
			}
			err := OpenAICompletionStreamDropError(s)
			if err == nil || err.Info.Kind != StreamFailureStreamDrop || !strings.Contains(err.Error(), tc.detail) {
				t.Fatalf("expected %q drop, got %#v", tc.detail, err)
			}
		})
	}
	s := NewOpenAICompletionStreamState()
	s.MarkDone()
	if err := OpenAICompletionStreamDropError(s); err != nil {
		t.Fatalf("[DONE] prevents drop: %v", err)
	}
}

func TestStreamOpenAICompletionsMakesRequestAndReturnsFinalMessage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("authorization = %q", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hello\"},\"finish_reason\":null}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer server.Close()
	key := "test-key"
	model := Model{ID: "test", Name: "test", Api: APIOpenAICompletions, Provider: "openai", BaseURL: server.URL, Input: []types.ModelInput{types.ModelInputText}, Cost: types.ModelCost{Input: 1, Output: 2}, MaxTokens: 1024}
	stream := StreamOpenAICompletions(&model, &Context{}, &OpenAICompletionOptions{Base: StreamOptions{APIKey: &key}})
	message, err := stream.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if message.StopReason != types.StopReasonStop || len(message.Content) != 1 || message.Content[0].Text == nil || message.Content[0].Text.Text != "hello" {
		t.Fatalf("unexpected final message: %#v", message)
	}
}

func TestCompletionStreamMergesReasoningDetailsAndBindsToolSignature(t *testing.T) {
	s := NewOpenAICompletionStreamState()
	chunks := []string{
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_x","function":{"name":"run","arguments":"{\"x\":"}}],"reasoning_details":[{"index":2,"type":"reasoning.encrypted","id":"call_x","data":"cipher","summary":"first"}]}}]}`,
		`{"choices":[{"delta":{"reasoning_details":[{"index":2,"type":"reasoning.encrypted","id":"call_x","data":"cipher","summary":"second"}]}}]}`,
	}
	for _, chunk := range chunks {
		if _, err := s.HandleChunk(json.RawMessage(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.ReasoningDetails[2]["summary"]; got != "firstsecond" {
		t.Fatalf("merged summary = %#v", got)
	}
	calls := s.ToolCalls()
	if len(calls) != 1 || calls[0].ThoughtSignature == "" {
		t.Fatalf("encrypted reasoning was not bound to the tool call: %#v", calls)
	}
	content := completionOutputContent(s)
	if len(content) != 2 || content[1].Thinking == nil || content[1].Thinking.Redacted == nil || !*content[1].Thinking.Redacted {
		t.Fatalf("reasoning-details block was not preserved: %#v", content)
	}
}

func TestStreamOpenAICompletionsReportsDroppedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"))
	}))
	defer server.Close()
	key := "test-key"
	model := Model{ID: "test", Name: "test", Api: APIOpenAICompletions, Provider: "openai", BaseURL: server.URL, Input: []types.ModelInput{types.ModelInputText}, Cost: types.ModelCost{Input: 1, Output: 2}, MaxTokens: 1024}
	message := StreamOpenAICompletions(&model, &Context{}, &OpenAICompletionOptions{Base: StreamOptions{APIKey: &key}}).Result()
	if message == nil || message.StopReason != types.StopReasonError || message.ErrorMessage == nil || !strings.Contains(*message.ErrorMessage, "stream_drop") {
		t.Fatalf("expected stream-drop error, got %#v", message)
	}
}
