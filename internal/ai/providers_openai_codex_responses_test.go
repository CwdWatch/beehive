package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"github.com/csmoke66/beehive/internal/types"
)

func TestBuildCodexRequestBodyMatchesProviderGuidanceAndTailShape(t *testing.T) {
	input := []any{map[string]any{"role": "user", "content": "hello"}}
	body := BuildCodexRequestBody("gpt-6.2-astra", "guidance", input, map[string]any{"cacheable_guidance": true, "tail_context": "note", "reasoning_effort": "high"})
	if body["instructions"] != "" {
		t.Fatalf("cacheable instructions = %#v", body["instructions"])
	}
	want := []any{input[0], map[string]any{"role": "developer", "content": "note"}}
	if !reflect.DeepEqual(body["input"], want) {
		t.Fatalf("input = %#v; want %#v", body["input"], want)
	}
	if !reflect.DeepEqual(input, []any{map[string]any{"role": "user", "content": "hello"}}) {
		t.Fatalf("input was mutated: %#v", input)
	}
	if !reflect.DeepEqual(body["reasoning"], map[string]any{"effort": "high", "summary": "auto"}) {
		t.Fatalf("reasoning = %#v", body["reasoning"])
	}
}

func TestCodexVisibleEventClassifier(t *testing.T) {
	for _, typ := range []string{"response.completed", "response.done", "response.incomplete", "response.output_item.added", "response.reasoning_summary_text.delta", "response.content_part.added", "response.refusal.delta", "response.function_call_arguments.delta"} {
		if !IsCodexVisibleResponseEvent(typ) {
			t.Errorf("%s should be visible", typ)
		}
	}
	for _, typ := range []string{"response.created", "response.in_progress", "codex.response.metadata", "error"} {
		if IsCodexVisibleResponseEvent(typ) {
			t.Errorf("%s should be internal", typ)
		}
	}
}

func TestCodexFollowupToolCallIDsStayValidOnWire(t *testing.T) {
	cases := []struct {
		name, recordedID, wantItemID string
	}{
		{name: "item id preserved", recordedID: "call_abc|fc_123", wantItemID: "fc_123"},
		{name: "missing item id omitted", recordedID: "call_abc|"},
	}
	token := openAICodexTestToken("acct")
	transport := Transport("sse")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requestBodies := make(chan []byte, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read request body: %v", err)
					return
				}
				requestBodies <- body
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"output\":[]}}\n\n")
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
			}))
			defer server.Close()
			model := Model{ID: "gpt-5.1-codex", Api: APIOpenAICodexResponses, Provider: "openai-codex", BaseURL: server.URL}
			var arguments types.OrderedObject
			if err := json.Unmarshal([]byte(`{"cmd":"ls"}`), &arguments); err != nil {
				t.Fatal(err)
			}
			assistant := &types.AssistantMessage{
				Api: string(APIOpenAICodexResponses), Provider: "openai-codex", Model: model.ID,
				Content: []types.AssistantContentBlock{{Type: "toolCall", ToolCall: &types.ToolCall{ID: tc.recordedID, Name: "bash", Arguments: arguments}}},
			}
			input := Context{Messages: []types.Message{
				{Role: "user", User: &types.UserMessage{Content: types.UserContent{Text: "run ls"}}},
				{Role: "assistant", Assistant: assistant},
				{Role: "toolResult", ToolResult: &types.ToolResultMessage{ToolCallID: tc.recordedID, ToolName: "bash", Content: []types.UserContentBlock{{Type: "text", Text: "ok"}}}},
			}}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			options := &StreamOptions{Signal: ctx, APIKey: &token, Transport: &transport}
			_, message := streamEvents(t, (OpenAICodexResponsesProvider{}).Stream(model, input, options))
			if message == nil || message.ErrorMessage != nil {
				t.Fatalf("Codex stream failed: %#v", message)
			}
			var request map[string]any
			select {
			case body := <-requestBodies:
				if err := json.Unmarshal(body, &request); err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			items, ok := request["input"].([]any)
			if !ok {
				t.Fatalf("request input = %#v", request["input"])
			}
			var functionCall, functionOutput map[string]any
			for _, raw := range items {
				item, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				if item["type"] == "function_call" {
					functionCall = item
				}
				if item["type"] == "function_call_output" {
					functionOutput = item
				}
				for _, key := range []string{"id", "call_id"} {
					if value, ok := item[key].(string); ok && value == "" {
						t.Fatalf("empty %s in request item: %#v", key, item)
					}
				}
			}
			if functionCall == nil || functionCall["call_id"] != "call_abc" {
				t.Fatalf("function_call item = %#v", functionCall)
			}
			if tc.wantItemID == "" {
				if _, exists := functionCall["id"]; exists {
					t.Fatalf("missing item id should be omitted: %#v", functionCall)
				}
			} else if functionCall["id"] != tc.wantItemID {
				t.Fatalf("function_call id = %#v, want %q", functionCall["id"], tc.wantItemID)
			}
			if functionOutput == nil || functionOutput["call_id"] != "call_abc" {
				t.Fatalf("function_call_output item = %#v", functionOutput)
			}
		})
	}
}

func TestCodexCompletedToolCallStopReason(t *testing.T) {
	for _, transport := range []Transport{"sse", "websocket"} {
		for _, tc := range []struct {
			status string
			want   types.StopReason
		}{{"completed", types.StopReasonToolUse}, {"incomplete", types.StopReasonLength}} {
			t.Run(string(transport)+"/"+tc.status, func(t *testing.T) {
				response := `{"type":"response.completed","response":{"id":"resp_1","status":"` + tc.status + `","output":[{"type":"function_call","id":"fc_1","call_id":"call_1","name":"bash","arguments":"{}"}]}}`
				ws := testCodexWebsocketHandler(func(conn *websocket.Conn) {
					var request string
					if websocket.Message.Receive(conn, &request) == nil {
						_ = websocket.Message.Send(conn, response)
					}
				})
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if transport == "websocket" {
						ws.ServeHTTP(w, r)
						return
					}
					_, _ = io.WriteString(w, "data: "+response+"\n\n")
				}))
				defer server.Close()
				token := openAICodexTestToken("acct")
				model := Model{ID: "gpt-5.1-codex", Api: APIOpenAICodexResponses, Provider: "openai-codex", BaseURL: server.URL}
				_, message := streamEvents(t, (OpenAICodexResponsesProvider{}).Stream(model, Context{}, &StreamOptions{APIKey: &token, Transport: &transport}))
				if message == nil || message.StopReason != tc.want {
					t.Fatalf("message = %#v, want stop reason %q", message, tc.want)
				}
			})
		}
	}
}

func TestCodexStreamedToolCallSurvivesEmptyTerminalOutput(t *testing.T) {
	for _, transport := range []Transport{"sse", "websocket"} {
		for _, output := range []string{"", `,"output":[]`} {
			t.Run(string(transport)+output, func(t *testing.T) {
				events := []string{
					`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"bash","arguments":""}}`,
					`{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"cmd\":\"ls\"}"}`,
					`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"bash","arguments":"{\"cmd\":\"ls\"}"}}`,
					`{"type":"response.completed","response":{"status":"completed"` + output + `}}`,
				}
				ws := testCodexWebsocketHandler(func(conn *websocket.Conn) {
					var request string
					if websocket.Message.Receive(conn, &request) == nil {
						for _, event := range events {
							_ = websocket.Message.Send(conn, event)
						}
					}
				})
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if transport == "websocket" {
						ws.ServeHTTP(w, r)
						return
					}
					for _, event := range events {
						_, _ = io.WriteString(w, "data: "+event+"\n\n")
					}
				}))
				defer server.Close()
				token := openAICodexTestToken("acct")
				model := Model{ID: "gpt-5.1-codex", Api: APIOpenAICodexResponses, Provider: "openai-codex", BaseURL: server.URL}
				_, message := streamEvents(t, (OpenAICodexResponsesProvider{}).Stream(model, Context{}, &StreamOptions{APIKey: &token, Transport: &transport}))
				var args types.OrderedObject
				_ = json.Unmarshal([]byte(`{"cmd":"ls"}`), &args)
				want := []types.AssistantContentBlock{{Type: "toolCall", ToolCall: &types.ToolCall{ID: "call_1|fc_1", Name: "bash", Arguments: args}}}
				if message == nil {
					t.Fatal("missing message")
				}
				gotJSON, _ := json.Marshal(message.Content)
				wantJSON, _ := json.Marshal(want)
				if message.StopReason != types.StopReasonToolUse || string(gotJSON) != string(wantJSON) {
					t.Fatalf("content = %s, stop reason = %q; want %s and toolUse", gotJSON, message.StopReason, wantJSON)
				}
			})
		}
	}
}

func TestCodexSSEUsagePreservesLargeCounters(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `data: {"type":"response.completed","response":{"status":"completed","output":[],"usage":{"input_tokens":9007199254740993,"output_tokens":9007199254740995,"total_tokens":18014398509481989,"input_tokens_details":{"cached_tokens":9007199254740991}}}}`+"\n\n")
	}))
	defer server.Close()
	token := openAICodexTestToken("acct")
	transport := Transport("sse")
	model := Model{ID: "gpt-5.5", Api: APIOpenAICodexResponses, Provider: "openai-codex", BaseURL: server.URL}
	_, message := streamEvents(t, (OpenAICodexResponsesProvider{}).Stream(model, Context{}, &StreamOptions{APIKey: &token, Transport: &transport}))
	want := types.Usage{Input: 2, Output: 9007199254740995, CacheRead: 9007199254740991, TotalTokens: 18014398509481989}
	if message == nil || message.Usage != want {
		t.Fatalf("usage = %#v, want %#v", message, want)
	}
}

func TestCodexSSEOmitsServiceTierAndPricesResponseTier(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = io.WriteString(w, `data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","service_tier":"default","output":[],"usage":{"input_tokens":1000000,"output_tokens":1000000,"total_tokens":2000000,"input_tokens_details":{"cached_tokens":250000,"cache_write_tokens":49000}}}}`+"\n\n")
	}))
	defer server.Close()
	token := openAICodexTestToken("acct")
	transport := Transport("sse")
	tier := ServiceTier("auto")
	model := Model{ID: "gpt-5.5", Api: APIOpenAICodexResponses, Provider: "openai-codex", BaseURL: server.URL, Cost: types.ModelCost{Input: 4, Output: 8, CacheRead: 2}}
	_, message := streamEvents(t, (OpenAICodexResponsesProvider{}).Stream(model, Context{}, &StreamOptions{APIKey: &token, Transport: &transport, ServiceTier: &tier}))
	if _, ok := body["service_tier"]; ok {
		t.Fatalf("codex request sent service_tier: %v", body["service_tier"])
	}
	want := types.Usage{Input: 750000, Output: 1000000, CacheRead: 250000, TotalTokens: 2000000, Cost: types.UsageCost{Input: 3, Output: 8, CacheRead: 0.5, Total: 11.5}}
	if message == nil || message.Usage != want {
		t.Fatalf("usage = %#v, want %#v", message, want)
	}
}
