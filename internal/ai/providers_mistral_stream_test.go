package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestMistralStreamStopAndUTF16Truncation(t *testing.T) {
	reason := "tool_calls"
	if got := mapMistralChatStopReason(&reason); got != StopReasonToolUse {
		t.Fatal(got)
	}
	if got := truncateMistralErrorText("a😀bc", 2); got != "a... [truncated 3 chars]" {
		t.Fatal(got)
	}
}

func TestStreamMistralStreamsTextThinkingToolsAndUsage(t *testing.T) {
	var requestBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.ProtoMajor != 1 {
			t.Errorf("HTTP protocol = %s, want HTTP/1.x", r.Proto)
		}
		if got := r.Header.Get("X-Request-Id"); got != "" {
			t.Errorf("unexpected request ID header: %q", got)
		}
		if got := r.Header.Get("X-Test"); got != "header" {
			t.Errorf("custom header = %q", got)
		}
		if got := r.Header.Get("X-Affinity"); got != "session-1" {
			t.Errorf("affinity header = %q", got)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("authorization = %q", got)
		}
		if got := r.Header.Get("Accept"); got != "text/event-stream" {
			t.Errorf("accept = %q", got)
		}
		if err := json.NewDecoder(r.Body).Decode(&requestBody); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-ID", "header-only-id")
		for _, chunk := range []string{
			`{"id":"resp-1","choices":[{"delta":{"content":"hello"},"finish_reason":null}]}`,
			`{"id":"resp-1","choices":[{"delta":{"content":[{"type":"thinking","thinking":[{"text":"hmm"}]}]},"finish_reason":null}]}`,
			`{"id":"resp-1","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","function":{"name":"lookup","arguments":"{\"q\":"}}]},"finish_reason":null}]}`,
			`{"id":"resp-1","choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\"}"}}]},"finish_reason":null}]}`,
			`{"id":"resp-1","choices":[{"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":0}}`,
		} {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	model := Model{ID: "mistral-large-latest", Name: "mistral-large", Api: APIMistralConversations, Provider: "mistral", BaseURL: server.URL, Input: []types.ModelInput{types.ModelInputText}, Cost: types.ModelCost{Input: 1, Output: 2}, MaxTokens: 8192}
	key, sessionID := "test-key", "session-1"
	options := &MistralOptions{Base: StreamOptions{APIKey: &key, SessionID: &sessionID, Headers: map[string]string{"X-Test": "header"}}}
	stream := streamMistral(&model, &Context{Messages: []types.Message{}}, options)
	events := stream.Collect()
	got := stream.Result()
	if got == nil {
		t.Fatal("missing final message")
	}
	if got.ResponseID == nil || *got.ResponseID != "resp-1" {
		t.Fatalf("response id = %v", got.ResponseID)
	}
	if got.StopReason != StopReasonToolUse {
		t.Fatalf("stop reason = %s", got.StopReason)
	}
	if got.Usage.Input != 3 || got.Usage.Output != 2 || got.Usage.TotalTokens != 5 {
		t.Fatalf("usage = %+v", got.Usage)
	}
	if len(got.Content) != 3 || got.Content[0].Text.Text != "hello" || got.Content[1].Thinking.Thinking != "hmm" {
		t.Fatalf("content = %#v", got.Content)
	}
	tool := got.Content[2].ToolCall
	if tool == nil || tool.Name != "lookup" {
		t.Fatalf("tool call = %#v", tool)
	}
	var args map[string]string
	if err := func() error {
		b, err := json.Marshal(tool.Arguments)
		if err != nil {
			return err
		}
		return json.Unmarshal(b, &args)
	}(); err != nil || args["q"] != "x" {
		t.Fatalf("args=%v err=%v", args, err)
	}
	if len(events) == 0 || events[0].Type != "start" || events[len(events)-1].Type != "done" {
		t.Fatalf("event sequence ends: %#v", events)
	}
	if requestBody["stream"] != true {
		t.Fatalf("request payload = %#v", requestBody)
	}
}

func TestMistralBuildRequestHeadersAndReasoning(t *testing.T) {
	model := Model{ID: "mistral-small-2603", Reasoning: true, Headers: map[string]string{"X-Affinity": "model-affinity", "X-Test": "model"}}
	key, session, none := "api-key", "session", "none"
	opts := &MistralOptions{Base: StreamOptions{Headers: map[string]string{"x-test": "options"}, SessionID: &session}}
	headers := buildMistralRequestHeaders(&model, opts, key)
	get := func(name string) string {
		for key, value := range headers {
			if strings.EqualFold(key, name) {
				return value
			}
		}
		return ""
	}
	if get("authorization") != "Bearer api-key" || get("X-Affinity") != "model-affinity" || get("x-test") != "options" {
		t.Fatalf("headers = %#v", headers)
	}
	model.ThinkingLevelMap = map[types.ModelThinkingLevel]*string{ThinkingLevelHigh: &none}
	if got := mapMistralReasoningEffort(&model, ThinkingLevelHigh); got != MistralReasoningNone {
		t.Fatalf("mapped none effort = %v", got)
	}
	model.ThinkingLevelMap[ThinkingLevelHigh] = nil
	if got := mapMistralReasoningEffort(&model, ThinkingLevelHigh); got != MistralReasoningHigh {
		t.Fatalf("default effort = %v", got)
	}
	if !mistralUsesReasoningEffort(model.ID) || mistralUsesReasoningEffort("mistral-large-latest") {
		t.Fatal("reasoning effort model selection changed")
	}
}

func TestMistralHTTPErrorAndConnectionFailureParity(t *testing.T) {
	if got := mistralHTTPError(400, `{"message":"bad request"}`, "application/json").Error(); got != `Mistral API error (400): {"message":"bad request"}` {
		t.Fatal(got)
	}
	if got := mistralHTTPError(400, "", "application/json").Error(); got != `Mistral API error (400): API error occurred: Status 400. Body: ""` {
		t.Fatal(got)
	}
	output := types.AssistantMessage{StopReason: StopReasonError}
	err := mistralHTTPError(400, `{"message":"bad request"}`, "application/json")
	recordMistralStreamFailure(&output, err)
	if len(output.Diagnostics) != 1 || output.Diagnostics[0].Error == nil || output.Diagnostics[0].Error.Name == nil || *output.Diagnostics[0].Error.Name != "SDKError" {
		t.Fatalf("diagnostics = %#v", output.Diagnostics)
	}
	encoded, marshalErr := json.Marshal(output.Diagnostics[0].Details)
	if marshalErr != nil || !strings.Contains(string(encoded), `"kind":"invalid_request"`) || !strings.Contains(string(encoded), `"status":400`) {
		t.Fatalf("details=%s err=%v", encoded, marshalErr)
	}
	connect := mistralConnectionFailure(errors.New("connect: connection refused"), nil)
	if got := connect.Error(); got != mistralConnectErrorMessage {
		t.Fatal(got)
	}
	timeoutMS := uint64(30000)
	timeout := mistralConnectionFailure(context.DeadlineExceeded, &timeoutMS)
	if got := timeout.Error(); got != "Request timed out: request exceeded the 30000ms timeout" {
		t.Fatal(got)
	}
}
