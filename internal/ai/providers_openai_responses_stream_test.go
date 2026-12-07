package ai

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResponsesTerminalStatusAndFailureMetadata(t *testing.T) {
	writer, _ := CreateAssistantMessageEventStream()
	processor := NewResponsesStreamProcessor(Model{Api: APIOpenAIResponses}, writer)
	if err := processor.HandleEvent(map[string]any{"type": "response.incomplete", "response": map[string]any{"status": "completed"}}); err != nil {
		t.Fatal(err)
	}
	if processor.output.StopReason != "stop" || processor.state.StopReason != "stop" {
		t.Fatalf("incomplete status: output=%s state=%s", processor.output.StopReason, processor.state.StopReason)
	}
	for _, event := range []map[string]any{
		{"type": "response.failed", "response": map[string]any{"error": map[string]any{"code": "rate_limit_exceeded", "message": "slow down"}}},
		{"type": "error", "code": "rate_limit_exceeded", "message": "slow down"},
		{"type": "response.failed", "response": map[string]any{"incomplete_details": map[string]any{"reason": "rate_limit_exceeded"}}},
	} {
		err := processor.HandleEvent(event)
		failure, ok := err.(*StreamFailureError)
		if !ok || failure.Info.ProviderErrorType == nil || *failure.Info.ProviderErrorType != "rate_limit_exceeded" || failure.Info.Kind != StreamFailureRateLimit {
			t.Fatalf("event=%#v failure=%#v", event, err)
		}
	}
}

func TestResponsesStreamStateReconstructsOutputItemsAndArguments(t *testing.T) {
	s := NewResponsesStreamState()
	events := []map[string]any{
		{"type": "response.output_item.added", "output_index": float64(0), "item": map[string]any{"id": "msg_1", "type": "message", "content": []any{map[string]any{"type": "output_text", "text": ""}}}},
		{"type": "response.output_text.delta", "output_index": float64(0), "delta": "hello"},
		{"type": "response.output_item.added", "output_index": float64(1), "item": map[string]any{"id": "fc_1", "type": "function_call", "call_id": "call_1", "name": "lookup", "arguments": ""}},
		{"type": "response.function_call_arguments.delta", "output_index": float64(1), "delta": "{\"q\":\"x\"}"},
		{"type": "response.output_item.done", "output_index": float64(1), "item": map[string]any{"id": "fc_1", "type": "function_call", "call_id": "call_1", "name": "lookup", "arguments": ""}},
	}
	for _, event := range events {
		if err := s.HandleResponsesEvent(event); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.Content[0]["text"]; got != "hello" {
		t.Fatalf("text = %#v", got)
	}
	if got := s.arguments[1]; got != "{\"q\":\"x\"}" {
		t.Fatalf("arguments = %q", got)
	}
	if got := s.OutputItems[1]["type"]; got != "function_call" {
		t.Fatalf("output item type = %#v", got)
	}
}

func TestResponsesStreamStateTerminalUsageAndFailure(t *testing.T) {
	s := NewResponsesStreamState()
	if err := s.HandleResponsesEvent(map[string]any{"type": "response.incomplete", "response": map[string]any{"id": "resp_1", "status": "incomplete", "usage": map[string]any{"input_tokens": 9}}}); err != nil {
		t.Fatal(err)
	}
	if !s.Terminal || s.ResponseID != "resp_1" || s.StopReason != "length" || s.Usage["input_tokens"] != 9 {
		t.Fatalf("state = %#v", s)
	}
	failed := NewResponsesStreamState()
	if err := failed.HandleResponsesEvent(map[string]any{"type": "response.failed", "response": map[string]any{"error": map[string]any{"message": "quota exceeded"}}}); err != nil {
		t.Fatal(err)
	}
	if !failed.Terminal || failed.Failure != "unknown: quota exceeded" {
		t.Fatalf("failure state = %#v", failed)
	}
}

func TestResponsesProcessorPublishesTextToolAndCompletion(t *testing.T) {
	model := Model{ID: "gpt-5", Api: APIOpenAIResponses, Provider: "openai"}
	writer, stream := CreateAssistantMessageEventStream()
	processor := NewResponsesStreamProcessor(model, writer)
	processor.Start()
	events := []map[string]any{
		{"type": "response.output_item.added", "output_index": float64(0), "item": map[string]any{"id": "m1", "type": "message", "content": []any{map[string]any{"type": "output_text", "text": ""}}}},
		{"type": "response.output_text.delta", "output_index": float64(0), "delta": "hello"},
		{"type": "response.output_item.done", "output_index": float64(0), "item": map[string]any{"id": "m1", "type": "message", "phase": "final_answer", "content": []any{map[string]any{"type": "output_text", "text": "hello"}}}},
		{"type": "response.completed", "response": map[string]any{"id": "r1", "status": "completed", "usage": map[string]any{"input_tokens": float64(4), "output_tokens": float64(2), "total_tokens": float64(6)}}},
	}
	for _, event := range events {
		if err := processor.HandleEvent(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := processor.Finish(); err != nil {
		t.Fatal(err)
	}
	result := processor.finish(ResponsesStreamHooks{})
	if result.ResponseID == nil || *result.ResponseID != "r1" || result.Content[0].Text == nil || result.Content[0].Text.Text != "hello" || result.StopReason != "stop" {
		t.Fatalf("message=%#v", result)
	}
	if !writer.IsDone() {
		t.Fatal("writer was not completed")
	}
	count := 0
	for {
		if _, ok := stream.NextEvent(); !ok {
			break
		}
		count++
	}
	if count < 5 {
		t.Fatalf("got %d events", count)
	}
}

func TestResponsesCompletedPreservesReportedCacheBuckets(t *testing.T) {
	var event map[string]any
	if err := json.Unmarshal([]byte(`{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":5,"output_tokens":2,"total_tokens":7,"input_tokens_details":{"cached_tokens":8,"cache_write_tokens":3}}}}`), &event); err != nil {
		t.Fatal(err)
	}
	writer, _ := CreateAssistantMessageEventStream()
	processor := NewResponsesStreamProcessor(Model{Api: APIOpenAIResponses}, writer)
	if err := processor.HandleEvent(event); err != nil {
		t.Fatal(err)
	}
	usage := processor.output.Usage
	if usage.Input != 0 || usage.Output != 2 || usage.CacheRead != 8 || usage.CacheWrite != 3 || usage.TotalTokens != 7 {
		t.Fatalf("usage = %#v", usage)
	}
}

func TestStreamResponsesRequestFeedsSSEProcessorAndCompletesWriter(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_test\"}}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_test\",\"status\":\"completed\"}}\n\n"))
	}))
	defer server.Close()
	model := Model{ID: "gpt-5", Api: APIOpenAIResponses, Provider: "openai"}
	writer, stream := CreateAssistantMessageEventStream()
	result, err := StreamResponsesRequest(model, StreamOptions{}, ResponsesRequest{URL: server.URL, Params: map[string]any{"stream": true}}, writer)
	if err != nil {
		t.Fatal(err)
	}
	if result.ResponseID == nil || *result.ResponseID != "resp_test" || !writer.IsDone() {
		t.Fatalf("message=%#v done=%v", result, writer.IsDone())
	}
	foundDone := false
	for {
		event, ok := stream.NextEvent()
		if !ok {
			break
		}
		if event.Type == "done" {
			foundDone = true
		}
	}
	if !foundDone {
		t.Fatal("stream did not emit a done event")
	}
}

func TestResponsesToolCallCompletionReason(t *testing.T) {
	writer, stream := CreateAssistantMessageEventStream()
	processor := NewResponsesStreamProcessor(Model{Api: APIOpenAIResponses, Provider: "openai"}, writer)
	events := []map[string]any{
		{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "lookup", "arguments": ""}},
		{"type": "response.function_call_arguments.delta", "output_index": 0, "delta": `{"q":"x"}`},
		{"type": "response.output_item.done", "output_index": 0, "item": map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "lookup", "arguments": `{"q":"x"}`}},
		{"type": "response.completed", "response": map[string]any{"status": "completed"}},
	}
	for _, event := range events {
		if err := processor.HandleEvent(event); err != nil {
			t.Fatal(err)
		}
	}
	message := processor.finish(ResponsesStreamHooks{})
	if message.StopReason != "toolUse" {
		t.Fatalf("stop reason = %q", message.StopReason)
	}
	for {
		event, ok := stream.NextEvent()
		if !ok {
			t.Fatal("missing done event")
		}
		if event.Type == "done" {
			if !strings.HasPrefix(string(event.Raw), `{"type":"done","reason":"toolUse","message":`) {
				t.Fatalf("done event field order = %s", event.Raw)
			}
			var decoded AssistantMessageEvent
			if err := json.Unmarshal(event.Raw, &decoded); err != nil {
				t.Fatalf("decode done event: %v", err)
			}
			var done struct {
				Reason DoneStopReason `json:"reason"`
			}
			if err := json.Unmarshal(decoded.Raw, &done); err != nil {
				t.Fatal(err)
			}
			if done.Reason != "toolUse" {
				t.Fatalf("done reason = %q; event = %s", done.Reason, decoded.Raw)
			}
			break
		}
	}
}

func TestResponsesSSEPreservesUsageAndToolArguments(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup","arguments":""}}

data: {"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"z\":9007199254740993,\"a\":1}"}

data: {"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup","arguments":"{\"z\":9007199254740993,\"a\":1}"}}

data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120,"input_tokens_details":{"cached_tokens":30,"cache_write_tokens":10}}}}

`))
	}))
	defer server.Close()
	writer, _ := CreateAssistantMessageEventStream()
	result, err := StreamResponsesRequest(Model{Api: APIOpenAIResponses, Provider: "openai"}, StreamOptions{}, ResponsesRequest{URL: server.URL, Params: map[string]any{"stream": true}}, writer)
	if err != nil {
		t.Fatal(err)
	}
	if result.Usage.Input != 60 || result.Usage.Output != 20 || result.Usage.CacheRead != 30 || result.Usage.CacheWrite != 10 || result.Usage.TotalTokens != 120 {
		t.Fatalf("usage = %#v", result.Usage)
	}
	if len(result.Content) != 1 || result.Content[0].ToolCall == nil {
		t.Fatalf("content = %#v", result.Content)
	}
	args, err := json.Marshal(result.Content[0].ToolCall.Arguments)
	if err != nil {
		t.Fatal(err)
	}
	if string(args) != `{"z":9007199254740993,"a":1}` {
		t.Fatalf("arguments = %s", args)
	}
}

func TestResponsesToolArgumentsPreservePartialAndDone(t *testing.T) {
	for _, standalone := range []bool{false, true} {
		writer, _ := CreateAssistantMessageEventStream()
		p := NewResponsesStreamProcessor(Model{Api: APIOpenAIResponses}, writer)
		if !standalone {
			for _, event := range []map[string]any{
				{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "function_call", "id": "f", "call_id": "c", "name": "lookup", "arguments": ""}},
				{"type": "response.function_call_arguments.delta", "output_index": 0, "delta": `{"z":9007199254740993,"a":[{"y":2,"b":"x`},
			} {
				if err := p.HandleEvent(event); err != nil {
					t.Fatal(err)
				}
			}
			got, _ := json.Marshal(p.output.Content[0].ToolCall.Arguments)
			if string(got) != `{"z":9007199254740993,"a":[{"y":2,"b":"x"}]}` {
				t.Fatalf("partial = %s", got)
			}
		}
		args := `{"z":9007199254740993,"a":1}`
		if !standalone {
			args = ""
		}
		if err := p.HandleEvent(map[string]any{"type": "response.output_item.done", "output_index": 0, "item": map[string]any{"type": "function_call", "id": "f", "call_id": "c", "name": "lookup", "arguments": args}}); err != nil {
			t.Fatal(err)
		}
		got, _ := json.Marshal(p.output.Content[0].ToolCall.Arguments)
		want := `{"z":9007199254740993,"a":1}`
		if !standalone {
			want = `{"z":9007199254740993,"a":[{"y":2,"b":"x"}]}`
		}
		if string(got) != want {
			t.Fatalf("standalone %v done = %s, want %s", standalone, got, want)
		}
	}
}

func TestResponsesCompleteArgumentsNormalizeFloatsAndPreserveOrder(t *testing.T) {
	writer, _ := CreateAssistantMessageEventStream()
	p := NewResponsesStreamProcessor(Model{Api: APIOpenAIResponses}, writer)
	event := map[string]any{"type": "response.output_item.done", "output_index": float64(0), "item": map[string]any{"type": "function_call", "id": "f", "call_id": "c", "name": "test", "arguments": `{"z":1e0,"big":18446744073709551615,"nested":[{"b":2.50,"a":-0.0}]}`}}
	if err := p.HandleEvent(event); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(p.output.Content[0].ToolCall.Arguments)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"z":1.0,"big":18446744073709551615,"nested":[{"b":2.5,"a":-0.0}]}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
