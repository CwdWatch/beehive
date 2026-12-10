package core

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

type requestTimingTestStream struct {
	events []agent.AssistantMessageEvent
}

func (s *requestTimingTestStream) NextEvent(context.Context) (*agent.AssistantMessageEvent, error) {
	if len(s.events) == 0 {
		return nil, nil
	}
	event := s.events[0]
	s.events = s.events[1:]
	return &event, nil
}
func (s *requestTimingTestStream) Result() (agent.AssistantMessage, error) {
	return agent.AssistantMessage{}, nil
}
func (*requestTimingTestStream) Close() {}

func TestRequestTimingWiresPayloadAndCorrelatesStream(t *testing.T) {
	agentDir := t.TempDir()
	wiring := NewRequestTimingWiring(func() bool { return true }, agentDir)
	transform := InstrumentTransformContext(wiring, PassThroughTransform())
	if _, err := transform(context.Background(), nil, agent.Never()); err != nil {
		t.Fatal(err)
	}
	convert := InstrumentConvertToLLM(wiring, func(context.Context, []agent.AgentMessage) (agent.ProviderMessages, error) {
		return agent.ProviderMessages{Messages: []agent.AgentMessage{}}, nil
	})
	converted, err := convert(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	model := agent.Model{ID: "model-id", Provider: "provider", API: "api"}
	llmContext := agent.LlmContext{Messages: converted.Messages}
	streamFn := InstrumentStreamFn(wiring, func(_ context.Context, _ agent.Model, _ agent.LlmContext, options agent.StreamRequestOptions) (agent.ModelStream, error) {
		if options.OnPayload == nil || options.OnResponse == nil {
			t.Fatal("request timing hooks were not installed")
		}
		payload := map[string]any{"prompt": "hello"}
		if _, replace := options.OnPayload(payload, model); !replace {
			t.Fatal("payload hook did not preserve the serialized body")
		}
		options.OnResponse(agent.ProviderResponse{Status: 200}, model)
		message := agent.AssistantMessage{Usage: agent.Usage{Input: 2, Output: 3}, StopReason: agent.StopReasonStop}
		return &requestTimingTestStream{events: []agent.AssistantMessageEvent{
			{Kind: "start"}, {Kind: "textStart"}, {Kind: "done", Reason: agent.StopReasonStop, Message: &message},
		}}, nil
	})
	stream, err := streamFn(context.Background(), model, llmContext, agent.StreamRequestOptions{Reasoning: agent.ThinkingOff, Signal: agent.Never()})
	if err != nil {
		t.Fatal(err)
	}
	for {
		event, err := stream.NextEvent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if event == nil {
			break
		}
	}
	stream.Close()

	contents, err := os.ReadFile(filepath.Join(agentDir, "logs", "agent.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, line := range bytes.Split(contents, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatal(err)
		}
		if entry["requestSeq"] != float64(1) {
			t.Fatalf("request sequence = %v, want 1", entry["requestSeq"])
		}
		if phase, ok := entry["phase"].(string); ok {
			seen[phase] = true
		}
		if entry["model"] != "model-id" && entry["phase"] != "prompt-built" {
			t.Fatalf("model identity missing from entry: %#v", entry)
		}
	}
	for _, phase := range []string{"prompt-built", "request-sent", "first-byte", "first-token", "stream-done"} {
		if !seen[phase] {
			t.Errorf("missing timing phase %q", phase)
		}
	}
}
