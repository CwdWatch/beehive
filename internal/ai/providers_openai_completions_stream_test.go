package ai

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
	var update struct {
		Delta   string                  `json:"delta"`
		Partial *types.AssistantMessage `json:"partial"`
	}
	for _, event := range stream.Collect() {
		if event.Type == "text_delta" {
			if err := json.Unmarshal(event.Raw, &update); err != nil {
				t.Fatal(err)
			}
		}
	}
	if update.Delta != "hello" || update.Partial == nil {
		t.Fatalf("incomplete streaming update: %+v", update)
	}
	message, err := stream.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if message.StopReason != types.StopReasonStop || len(message.Content) != 1 || message.Content[0].Text == nil || message.Content[0].Text.Text != "hello" {
		t.Fatalf("unexpected final message: %#v", message)
	}
}

func TestCompletionStreamCapturesFirstDifferentResponseModel(t *testing.T) {
	server := serveSSE(`data: {"model":"glm-test","choices":[{"delta":{"content":"hi"}}]}

data: {"model":"served-model","choices":[{"delta":{},"finish_reason":"stop"}]}

data: {"model":"another-model","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":3}}

data: [DONE]

`)
	defer server.Close()
	_, message := streamEvents(t, completionStream(t, server.URL, nil))
	if message.ResponseModel == nil || *message.ResponseModel != "served-model" {
		t.Fatalf("response model = %v, want served-model", message.ResponseModel)
	}
	if message.Usage.Input != 10 || message.Usage.Output != 3 || message.StopReason != types.StopReasonStop {
		t.Fatalf("unexpected final usage or finish: %#v", message)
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
	if failureKind(message) != "stream_drop" || len(message.Content) != 1 || message.Content[0].Text == nil || message.Content[0].Text.Text != "partial" {
		t.Fatalf("drop diagnostic or partial text missing: %#v", message)
	}
}

const (
	completionThinkingDelta = `data: {"choices":[{"delta":{"reasoning_content":"Let me work through this step by step. First I"},"finish_reason":null}]}

`
	completionTextDelta = `data: {"choices":[{"delta":{"role":"assistant","content":"Here is the first half of"},"finish_reason":null}]}

`
	completionFinish = `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}

`
	completionDone          = "data: [DONE]\n\n"
	completionToolCallDelta = `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"ipython","arguments":"{\"code\": \"print(17*23)\"}"}}]},"finish_reason":null}]}

`
	completionToolCallsFinish = `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}

`
)

func serveSSE(body string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(body))
	}))
}

func serveSSEHoldOpen(body string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(body))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
}

func completionStream(t *testing.T, baseURL string, timeoutMS *uint64) *AssistantMessageEventStream {
	t.Helper()
	key := "test"
	model := Model{
		ID: "glm-test", Name: "GLM test", Api: APIOpenAICompletions, Provider: "test-provider",
		BaseURL: baseURL, Reasoning: true, Input: []types.ModelInput{types.ModelInputText}, MaxTokens: 8192,
	}
	options := &OpenAICompletionOptions{Base: StreamOptions{APIKey: &key, TimeoutMS: timeoutMS}}
	return StreamOpenAICompletions(&model, &Context{}, options)
}

func streamEvents(t *testing.T, stream *AssistantMessageEventStream) ([]string, *types.AssistantMessage) {
	t.Helper()
	var eventTypes []string
	for {
		event, ok := stream.NextEvent()
		if !ok {
			t.Fatal("stream ended without a terminal event")
		}
		if event.Type == "done" || event.Type == "error" {
			return eventTypes, stream.Result()
		}
		eventTypes = append(eventTypes, event.Type)
	}
}

func failureKind(message *types.AssistantMessage) string {
	for _, diagnostic := range message.Diagnostics {
		if diagnostic.Type != "provider_stream_failure" {
			continue
		}
		var kind string
		if json.Unmarshal(diagnostic.Details.Values["kind"], &kind) == nil {
			return kind
		}
	}
	return ""
}

func thinkingText(message *types.AssistantMessage) string {
	if len(message.Content) > 0 && message.Content[0].Thinking != nil {
		return message.Content[0].Thinking.Thinking
	}
	return ""
}

func TestStreamOpenAICompletionsDroppedMidThinkingClassifiesAsStreamDrop(t *testing.T) {
	server := serveSSE(completionThinkingDelta)
	defer server.Close()
	eventTypes, message := streamEvents(t, completionStream(t, server.URL, nil))
	if message == nil || message.StopReason != types.StopReasonError || message.ErrorMessage == nil {
		t.Fatalf("dropped stream should end with an error: events=%v message=%#v", eventTypes, message)
	}
	if !strings.Contains(*message.ErrorMessage, "thinking block") || failureKind(message) != "stream_drop" {
		t.Fatalf("unexpected drop classification: %#v", message)
	}
	if got := thinkingText(message); got != "Let me work through this step by step. First I" {
		t.Fatalf("partial thinking = %q", got)
	}
}

func TestStreamOpenAICompletionsDroppedMidTextClassifiesAsStreamDrop(t *testing.T) {
	server := serveSSE(completionTextDelta)
	defer server.Close()
	eventTypes, message := streamEvents(t, completionStream(t, server.URL, nil))
	if message == nil || message.StopReason != types.StopReasonError || message.ErrorMessage == nil {
		t.Fatalf("dropped stream should end with an error: events=%v message=%#v", eventTypes, message)
	}
	if !strings.Contains(*message.ErrorMessage, "text block") || failureKind(message) != "stream_drop" {
		t.Fatalf("unexpected drop classification: %#v", message)
	}
	if len(message.Content) != 1 || message.Content[0].Text == nil || message.Content[0].Text.Text != "Here is the first half of" {
		t.Fatalf("partial text missing: %#v", message.Content)
	}
}

func TestStreamOpenAICompletionsEmptyBodyIsStreamDrop(t *testing.T) {
	server := serveSSE("")
	defer server.Close()
	eventTypes, message := streamEvents(t, completionStream(t, server.URL, nil))
	if message == nil || message.StopReason != types.StopReasonError || message.ErrorMessage == nil {
		t.Fatalf("empty body should end with an error: events=%v message=%#v", eventTypes, message)
	}
	if !strings.Contains(*message.ErrorMessage, "before any response content") || failureKind(message) != "stream_drop" {
		t.Fatalf("unexpected empty-stream classification: %#v", message)
	}
}

func TestStreamOpenAICompletionsFinishReasonWithoutDoneCompletes(t *testing.T) {
	server := serveSSE(completionTextDelta + completionFinish)
	defer server.Close()
	_, message := streamEvents(t, completionStream(t, server.URL, nil))
	if message == nil || message.StopReason != types.StopReasonStop || message.ErrorMessage != nil {
		t.Fatalf("finish_reason alone should complete: %#v", message)
	}
}

func TestStreamOpenAICompletionsDoneWithoutFinishReasonCompletes(t *testing.T) {
	server := serveSSE(completionTextDelta + completionDone)
	defer server.Close()
	_, message := streamEvents(t, completionStream(t, server.URL, nil))
	if message == nil || message.StopReason != types.StopReasonStop || message.ErrorMessage != nil {
		t.Fatalf("[DONE] alone should complete: %#v", message)
	}
}

func TestStreamOpenAICompletionsHealthyThinkingStreamCompletesWithoutDrop(t *testing.T) {
	server := serveSSE(completionThinkingDelta + completionFinish + completionDone)
	defer server.Close()
	_, message := streamEvents(t, completionStream(t, server.URL, nil))
	if message == nil || message.StopReason != types.StopReasonStop || message.ErrorMessage != nil || len(message.Diagnostics) != 0 {
		t.Fatalf("healthy stream should complete without a drop: %#v", message)
	}
	if got := thinkingText(message); got != "Let me work through this step by step. First I" {
		t.Fatalf("thinking block = %q", got)
	}
}

func TestCompletionDoneMarkerEndsOpenToolCallStream(t *testing.T) {
	body := completionTextDelta + completionToolCallDelta + completionToolCallsFinish + completionDone
	server := serveSSEHoldOpen(body)
	defer server.Close()
	timeoutMS := uint64(time.Second / time.Millisecond)
	_, message := streamEvents(t, completionStream(t, server.URL, &timeoutMS))
	if message == nil || message.StopReason != types.StopReasonToolUse || message.ErrorMessage != nil {
		t.Fatalf("[DONE] should end the open stream as a tool turn: %#v", message)
	}
	found := false
	for _, block := range message.Content {
		if block.ToolCall != nil && block.ToolCall.Name == "ipython" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("tool call missing after [DONE]: %#v", message.Content)
	}
}

func TestOpenAICompletionServiceTierPricing(t *testing.T) {
	cases := []struct {
		name, modelID, tier  string
		earlierTier          bool
		input, output, total float64
	}{
		{name: "priority captured from earlier chunk", modelID: "gpt-5.5", tier: "priority", earlierTier: true, input: 3.125, output: 25, total: 28.125},
		{name: "priority doubles newer model", modelID: "gpt-5.6", tier: "priority", input: 2.5, output: 20, total: 22.5},
		{name: "flex halves cost", modelID: "gpt-5.5", tier: "flex", input: 0.625, output: 5, total: 5.625},
		{name: "default keeps catalog cost", modelID: "gpt-5.5", tier: "default", input: 1.25, output: 10, total: 11.25},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			model := Model{ID: tc.modelID, Api: APIOpenAICompletions, Provider: "openai", Cost: types.ModelCost{Input: types.JsNumber(1.25), Output: types.JsNumber(10)}}
			message := completionMessageForModel(t, model, openAIServiceTierSSE(tc.tier, tc.earlierTier))
			assertCompletionCost(t, message, tc.input, tc.output, tc.total)
		})
	}
}

func TestOpenRouterCompletionServiceTierAndReportedCost(t *testing.T) {
	cases := []struct {
		name, usageFields    string
		input, output, total float64
	}{
		{name: "gateway priority does not change catalog price", input: 0.025, output: 0.025, total: 0.05},
		{name: "reported cost scales estimate", usageFields: `,"cost":0.07,"is_byok":false`, input: 0.035, output: 0.035, total: 0.07},
		{name: "BYOK includes upstream bill", usageFields: `,"cost":0.003,"is_byok":true,"cost_details":{"upstream_inference_cost":0.2}`, input: 0.1015, output: 0.1015, total: 0.203},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			model := Model{ID: "anthropic/claude-fable-5", Api: APIOpenAICompletions, Provider: "openrouter", Cost: types.ModelCost{Input: types.JsNumber(0.5), Output: types.JsNumber(0.5)}}
			message := completionMessageForModel(t, model, openRouterCompletionSSE(tc.usageFields))
			assertCompletionCost(t, message, tc.input, tc.output, tc.total)
		})
	}
}

func completionMessageForModel(t *testing.T, model Model, body string) *types.AssistantMessage {
	t.Helper()
	server := serveSSE(body)
	defer server.Close()
	model.BaseURL = server.URL
	key := "test"
	stream := StreamOpenAICompletions(&model, &Context{}, &OpenAICompletionOptions{Base: StreamOptions{APIKey: &key}})
	_, message := streamEvents(t, stream)
	if message == nil || message.ErrorMessage != nil || message.StopReason == types.StopReasonError {
		t.Fatalf("completion stream failed: %#v", message)
	}
	return message
}

func openAIServiceTierSSE(tier string, earlier bool) string {
	tierField := `,"service_tier":"` + tier + `"`
	contentTier := ""
	usageTier := tierField
	if earlier {
		contentTier = tierField
		usageTier = ""
	}
	content := `data: {"id":"chatcmpl-1","object":"chat.completion.chunk"` + contentTier + `,"choices":[{"index":0,"delta":{"role":"assistant","content":"Hi"}}]}` + "\n\n"
	usage := `data: {"id":"chatcmpl-1","object":"chat.completion.chunk"` + usageTier + `,"choices":[],"usage":{"prompt_tokens":1000000,"completion_tokens":1000000,"total_tokens":2000000,"prompt_tokens_details":{"cached_tokens":0}}}` + "\n\n"
	return content + usage + completionDone
}

func openRouterCompletionSSE(usageFields string) string {
	content := `data: {"id":"gen-01","object":"chat.completion.chunk","model":"anthropic/claude-fable-5","service_tier":"priority","choices":[{"index":0,"delta":{"role":"assistant","content":"Hi"}}]}` + "\n\n"
	usage := `data: {"id":"gen-01","object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":50000,"completion_tokens":50000,"total_tokens":100000,"prompt_tokens_details":{"cached_tokens":0}` + usageFields + `}}` + "\n\n"
	return content + usage + completionDone
}

func assertCompletionCost(t *testing.T, message *types.AssistantMessage, input, output, total float64) {
	t.Helper()
	if math.Abs(float64(message.Usage.Cost.Input)-input) > 1e-9 || math.Abs(float64(message.Usage.Cost.Output)-output) > 1e-9 || math.Abs(float64(message.Usage.Cost.Total)-total) > 1e-9 {
		t.Fatalf("cost = %#v, want input=%v output=%v total=%v", message.Usage.Cost, input, output, total)
	}
}

func TestOpenAICompletionsExplicitEmptyAPIKeyDoesNotFallBackToEnvironment(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "ambient")
	authorization := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization <- r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(completionTextDelta + completionFinish + completionDone))
	}))
	defer server.Close()
	empty := ""
	model := Model{ID: "gpt-5.5", Api: APIOpenAICompletions, Provider: "openai", BaseURL: server.URL}
	options := &SimpleStreamOptions{Base: StreamOptions{APIKey: &empty}}
	_, message := streamEvents(t, (OpenAICompletionsProvider{}).StreamSimple(model, Context{}, options))
	if message == nil || message.ErrorMessage != nil {
		t.Fatalf("explicit empty API key should be sent rather than treated as missing: %#v", message)
	}
	if got := <-authorization; got != "Bearer" {
		t.Fatalf("Authorization = %q, want the explicit empty key rather than the environment key", got)
	}
}
