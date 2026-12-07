package ai

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	shared "github.com/csmoke66/beehive/internal/types"
)

func TestAzureResponsesTerminalEventWithoutTrailingBlankLine(t *testing.T) {
	previous := http.DefaultClient
	defer func() { http.DefaultClient = previous }()
	http.DefaultClient = &http.Client{Transport: azureRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`data: {"type":"response.completed","response":{"id":"resp-1","status":"completed","usage":{"input_tokens":7,"output_tokens":3,"total_tokens":10}}}`)), Header: make(http.Header)}, nil
	})}
	key := "offline-test"
	model := Model{ID: "test", Api: APIAzureOpenAIResponses, Provider: "azure-openai-responses", BaseURL: "https://example.invalid"}
	_, message := streamEvents(t, (AzureOpenAIResponsesProvider{}).Stream(model, Context{}, &StreamOptions{APIKey: &key}))
	if message == nil || message.ResponseID == nil || *message.ResponseID != "resp-1" || message.Usage.TotalTokens != 10 || message.StopReason != shared.StopReasonStop {
		t.Fatalf("terminal message = %#v", message)
	}
}

func TestAzureResponsesStreamPreservesTerminalUsage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":100,\"output_tokens\":20,\"total_tokens\":120}}}\n\n"))
	}))
	defer server.Close()
	key := "offline-test"
	model := Model{ID: "test", Api: APIAzureOpenAIResponses, Provider: "azure-openai-responses", BaseURL: server.URL}
	_, message := streamEvents(t, (AzureOpenAIResponsesProvider{}).Stream(model, Context{}, &StreamOptions{APIKey: &key}))
	if message == nil || message.ErrorMessage != nil {
		t.Fatalf("stream failed: %#v", message)
	}
	if message.Usage.Input != 100 || message.Usage.Output != 20 || message.Usage.TotalTokens != 120 {
		t.Fatalf("usage = %#v", message.Usage)
	}
}

func TestAzureResponsesStreamPreservesLargeIntegerUsage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":9007199254740993,"output_tokens":1,"total_tokens":9007199254740994}}}` + "\n\n"))
	}))
	defer server.Close()
	key := "offline-test"
	model := Model{ID: "test", Api: APIAzureOpenAIResponses, Provider: "azure-openai-responses", BaseURL: server.URL}
	_, message := streamEvents(t, (AzureOpenAIResponsesProvider{}).Stream(model, Context{}, &StreamOptions{APIKey: &key}))
	if message == nil || message.ErrorMessage != nil {
		t.Fatalf("stream failed: %#v", message)
	}
	if message.Usage.Input != 9007199254740993 || message.Usage.TotalTokens != 9007199254740994 {
		t.Fatalf("usage = %#v", message.Usage)
	}
}

func TestAzureResponsesStreamProjectsCachedUsageWithoutTierPricing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"type":"response.completed","response":{"status":"completed","service_tier":"priority","usage":{"input_tokens":1000000,"output_tokens":100000,"total_tokens":1100000,"input_tokens_details":{"cached_tokens":200000,"cache_write_tokens":100000,"cache_write_tokens_details":{"ttl_12h_tokens":50000}}}}}` + "\n\n"))
	}))
	defer server.Close()
	key := "offline-test"
	model := Model{ID: "gpt-5", Api: APIAzureOpenAIResponses, Provider: "azure-openai-responses", BaseURL: server.URL, Cost: ModelCost{Input: 4, Output: 8, CacheRead: 1}}
	_, message := streamEvents(t, (AzureOpenAIResponsesProvider{}).Stream(model, Context{}, &StreamOptions{APIKey: &key}))
	if message == nil || message.ErrorMessage != nil {
		t.Fatalf("stream failed: %#v", message)
	}
	want := Usage{Input: 700000, Output: 100000, CacheRead: 200000, CacheWrite: 100000, TotalTokens: 1100000}
	cost := message.Usage.Cost
	message.Usage.Cost = UsageCost{}
	if message.Usage != want {
		t.Fatalf("usage = %#v, want %#v", message.Usage, want)
	}
	for name, values := range map[string][2]float64{
		"input": {float64(cost.Input), 2.8}, "output": {float64(cost.Output), 0.8},
		"cache read": {float64(cost.CacheRead), 0.2}, "cache write": {float64(cost.CacheWrite), 0.75},
		"total": {float64(cost.Total), 4.55},
	} {
		if math.Abs(values[0]-values[1]) > 1e-9 {
			t.Errorf("%s cost = %v, want %v", name, values[0], values[1])
		}
	}
}

type azureRoundTripFunc func(*http.Request) (*http.Response, error)

func (f azureRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAzureResponsesRequestUsesAPIKeyHeader(t *testing.T) {
	previous := http.DefaultClient
	defer func() { http.DefaultClient = previous }()
	var header http.Header
	http.DefaultClient = &http.Client{Transport: azureRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		header = r.Header.Clone()
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("data: [DONE]\n\n")), Header: make(http.Header)}, nil
	})}
	key := "offline-test"
	model := Model{ID: "test", Api: APIAzureOpenAIResponses, Provider: "azure-openai-responses", BaseURL: "https://res.openai.azure.com"}
	_, message := streamEvents(t, (AzureOpenAIResponsesProvider{}).Stream(model, Context{}, &StreamOptions{APIKey: &key}))
	if message == nil || message.ErrorMessage != nil {
		t.Fatalf("stream failed: %#v", message)
	}
	if header.Get("api-key") != key || header.Get("Authorization") != "" {
		t.Fatalf("headers = %#v; want api-key and no Authorization", header)
	}
}

func TestAzureResponsesReasoningLevelMapRequest(t *testing.T) {
	mapped, off := "custom-high", "disabled"
	high, low, disabled := ThinkingLevelHigh, ThinkingLevelLow, ThinkingLevelOff
	for _, tc := range []struct {
		name   string
		levels map[ModelThinkingLevel]*string
		level  *ModelThinkingLevel
		want   any
	}{
		{"mapped effort without reasoning flag", map[ModelThinkingLevel]*string{ThinkingLevelOff: nil, ThinkingLevelHigh: &mapped}, &high, map[string]any{"effort": "custom-high", "summary": "auto"}},
		{"clamped effort", map[ModelThinkingLevel]*string{ThinkingLevelOff: nil, ThinkingLevelLow: nil, ThinkingLevelMedium: nil, ThinkingLevelHigh: &mapped}, &low, map[string]any{"effort": "custom-high", "summary": "auto"}},
		{"mapped off", map[ModelThinkingLevel]*string{ThinkingLevelOff: &off, ThinkingLevelHigh: &mapped}, &disabled, map[string]any{"effort": "disabled"}},
		{"null off omitted", map[ModelThinkingLevel]*string{ThinkingLevelOff: nil, ThinkingLevelHigh: &mapped}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previous := http.DefaultClient
			defer func() { http.DefaultClient = previous }()
			var body map[string]any
			http.DefaultClient = &http.Client{Transport: azureRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("data: [DONE]\n\n")), Header: make(http.Header)}, nil
			})}
			key := "offline-test"
			model := Model{ID: "test", Api: APIAzureOpenAIResponses, Provider: "azure-openai-responses", BaseURL: "https://res.openai.azure.com", ThinkingLevelMap: tc.levels}
			_, message := streamEvents(t, (AzureOpenAIResponsesProvider{}).StreamSimple(model, Context{}, &SimpleStreamOptions{Base: StreamOptions{APIKey: &key}, Reasoning: tc.level}))
			if message == nil || message.ErrorMessage != nil {
				t.Fatalf("stream failed: %#v", message)
			}
			if !reflect.DeepEqual(body["reasoning"], tc.want) {
				t.Errorf("reasoning = %#v, want %#v", body["reasoning"], tc.want)
			}
		})
	}
}

func TestAzureResponsesURLRustFixtures(t *testing.T) {
	for _, tc := range []struct{ base, resource, version, want string }{
		{"https://res.openai.azure.com", "", "v1", "https://res.openai.azure.com/openai/v1/responses?api-version=v1"},
		{"https://res.openai.azure.com/openai/", "", "preview", "https://res.openai.azure.com/openai/v1/responses?api-version=preview"},
		{"https://gateway.example.com/openai", "", "2025-04-01-preview", "https://gateway.example.com/openai/responses?api-version=2025-04-01-preview"},
	} {
		got, err := ResolveAzureResponsesURL("", tc.base, tc.resource, tc.version)
		if err != nil || got != tc.want {
			t.Errorf("got %q, %v; want %q", got, err, tc.want)
		}
	}
}

func TestResolveAzureResponsesURL(t *testing.T) {
	got, err := ResolveAzureResponsesURL("", "", "acct", "2025-01-01-preview")
	if err != nil {
		t.Fatal(err)
	}
	want := "https://acct.openai.azure.com/openai/v1/responses?api-version=2025-01-01-preview"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
func TestParseDeploymentNameMap(t *testing.T) {
	got := ParseDeploymentNameMap(" gpt-5 = deploy-a,broken,other=deploy-b")
	if got["gpt-5"] != "deploy-a" || got["other"] != "deploy-b" || len(got) != 2 {
		t.Fatalf("unexpected mapping %#v", got)
	}
}

func TestBuildAzureResponsesParamsPreservesPresentEmptySessionID(t *testing.T) {
	params := BuildAzureResponsesParams("deployment", nil, map[string]any{"session_id": ""})
	if value, ok := params["prompt_cache_key"]; !ok || value != "" {
		t.Fatalf("prompt_cache_key = %#v, present = %t; want present empty string", value, ok)
	}
}

func TestAzureResponsesToolCallCompletion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"item1","call_id":"call1","name":"lookup","arguments":""}}` + "\n\n" + `data: {"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"q\":1}"}` + "\n\n" + `data: {"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"item1","call_id":"call1","name":"lookup","arguments":"{\"q\":1}"}}` + "\n\n" + `data: {"type":"response.completed","response":{"status":"completed"}}` + "\n\n"))
	}))
	defer server.Close()
	key := "offline-test"
	model := Model{ID: "test", Api: APIAzureOpenAIResponses, Provider: "azure-openai-responses", BaseURL: server.URL}
	_, message := streamEvents(t, (AzureOpenAIResponsesProvider{}).Stream(model, Context{}, &StreamOptions{APIKey: &key}))
	if message == nil || message.StopReason != shared.StopReasonToolUse || len(message.Content) != 1 || message.Content[0].ToolCall == nil || message.Content[0].ToolCall.Name != "lookup" {
		t.Fatalf("unexpected message: %#v", message)
	}
}

func TestAzureResponsesProjectsResponseIDWithoutResponseModel(t *testing.T) {
	for _, tc := range []struct {
		name, created, terminal string
		wantID                  *string
	}{
		{"ordinary", `{"id":"created-id","model":"azure-model"}`, `{"id":"terminal-id","model":"azure-model","status":"completed"}`, stringPointer("terminal-id")},
		{"created ID only", `{"id":"created-id","model":"azure-model"}`, `{"status":"completed"}`, stringPointer("created-id")},
		{"missing ID", `{"model":"azure-model"}`, `{"status":"completed"}`, nil},
		{"empty ID", `{"id":"","model":"azure-model"}`, `{"status":"completed"}`, stringPointer("")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previous := http.DefaultClient
			defer func() { http.DefaultClient = previous }()
			fixture := `data: {"type":"response.created","response":` + tc.created + "}\n\n" + `data: {"type":"response.completed","response":` + tc.terminal + "}\n\n"
			http.DefaultClient = &http.Client{Transport: azureRoundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(fixture)), Header: make(http.Header)}, nil
			})}
			key := "offline-test"
			model := Model{ID: "requested-model", Api: APIAzureOpenAIResponses, Provider: "azure-openai-responses", BaseURL: "https://example.invalid"}
			_, message := streamEvents(t, (AzureOpenAIResponsesProvider{}).Stream(model, Context{}, &StreamOptions{APIKey: &key}))
			if message == nil || !reflect.DeepEqual(message.ResponseID, tc.wantID) || message.ResponseModel != nil || message.Model != model.ID {
				t.Fatalf("message = %#v; want response ID %#v, no response model, model %q", message, tc.wantID, model.ID)
			}
		})
	}
}

func TestAzureResponsesOrdinaryTextEventOrder(t *testing.T) {
	fixture := []string{
		`{"type":"response.created","response":{"id":"resp-1"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"m1","content":[]}}`,
		`{"type":"response.content_part.added","output_index":0,"part":{"type":"output_text","text":""}}`,
		`{"type":"response.output_text.delta","output_index":0,"delta":"hello"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"m1","content":[{"type":"output_text","text":"hello"}]}}`,
		`{"type":"response.completed","response":{"id":"resp-1","status":"completed"}}`,
	}
	previous := http.DefaultClient
	defer func() { http.DefaultClient = previous }()
	http.DefaultClient = &http.Client{Transport: azureRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("data: " + strings.Join(fixture, "\n\ndata: ") + "\n\n")), Header: make(http.Header)}, nil
	})}
	key := "offline-test"
	model := Model{ID: "test", Api: APIAzureOpenAIResponses, Provider: "azure-openai-responses", BaseURL: "https://example.invalid"}
	events, message := streamEvents(t, (AzureOpenAIResponsesProvider{}).Stream(model, Context{}, &StreamOptions{APIKey: &key}))
	if want := []string{"start", "text_start", "text_delta", "text_end"}; !reflect.DeepEqual(events, want) {
		t.Fatalf("event order = %v, want %v", events, want)
	}
	if message == nil || len(message.Content) != 1 || message.Content[0].Text == nil || message.Content[0].Text.Text != "hello" {
		t.Fatalf("message = %#v", message)
	}
}

func TestAzureResponsesInterleavedTextAndTool(t *testing.T) {
	fixture := []string{
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"m1","content":[]}}`,
		`{"type":"response.content_part.added","output_index":0,"part":{"type":"output_text","text":""}}`,
		`{"type":"response.output_text.delta","output_index":0,"delta":"before"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"m1","content":[{"type":"output_text","text":"before"}]}}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"i1","call_id":"c1","name":"lookup","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":1,"delta":"{}"}`,
		`{"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","id":"i1","call_id":"c1","name":"lookup","arguments":"{}"}}`,
		`{"type":"response.output_item.added","output_index":2,"item":{"type":"message","id":"m2","content":[]}}`,
		`{"type":"response.content_part.added","output_index":2,"part":{"type":"output_text","text":""}}`,
		`{"type":"response.output_text.delta","output_index":2,"delta":"after"}`,
		`{"type":"response.output_item.done","output_index":2,"item":{"type":"message","id":"m2","content":[{"type":"output_text","text":"after"}]}}`,
		`{"type":"response.completed","response":{"status":"completed"}}`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, event := range fixture {
			_, _ = w.Write([]byte("data: " + event + "\n\n"))
		}
	}))
	defer server.Close()
	key := "offline-test"
	model := Model{ID: "test", Api: APIAzureOpenAIResponses, Provider: "azure-openai-responses", BaseURL: server.URL}
	stream := (AzureOpenAIResponsesProvider{}).Stream(model, Context{}, &StreamOptions{APIKey: &key})
	var deltas []string
	for {
		event, ok := stream.NextEvent()
		if !ok {
			t.Fatal("stream ended without a terminal event")
		}
		if event.Type == "text_delta" {
			var v struct {
				Delta string `json:"delta"`
			}
			if err := json.Unmarshal(event.Raw, &v); err != nil {
				t.Fatal(err)
			}
			deltas = append(deltas, v.Delta)
		}
		if event.Type == "done" || event.Type == "error" {
			break
		}
	}
	message := stream.Result()
	if message == nil || message.StopReason != shared.StopReasonToolUse || len(message.Content) != 3 || message.Content[0].Text == nil || message.Content[0].Text.Text != "before" || message.Content[1].ToolCall == nil || message.Content[1].ToolCall.Name != "lookup" || message.Content[2].Text == nil || message.Content[2].Text.Text != "after" {
		t.Fatalf("unexpected message: %#v", message)
	}
	if !reflect.DeepEqual(deltas, []string{"before", "after"}) {
		t.Fatalf("text deltas = %#v", deltas)
	}
}
