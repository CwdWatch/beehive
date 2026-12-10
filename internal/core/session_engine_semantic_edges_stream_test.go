package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	agent "github.com/csmoke66/beehive/internal/agent"
)

func TestWrapSemanticStreamFnAddsHeadersAndFinishesOnResult(t *testing.T) {
	path := filepath.Join(t.TempDir(), SemanticEdgesLedgerFilename)
	recorder := OpenSemanticEdgeRecorder(SemanticEdgeIdentity{SessionID: "session", LedgerPath: &path})
	message := agent.AssistantMessage{StopReason: agent.StopReasonStop}
	stream := agent.NewEventStream()
	stream.End(&message, nil)
	called := false
	wrapped := WrapSemanticStreamFn(recorder, func(_ context.Context, _ agent.Model, _ agent.LlmContext, options agent.StreamRequestOptions) (agent.ModelStream, error) {
		called = true
		if options.Headers[ModelRequestIDHeader] == "" || options.Headers[IdempotencyKeyHeader] != options.Headers[ModelRequestIDHeader] {
			t.Fatalf("request headers = %#v", options.Headers)
		}
		return stream, nil
	})
	wrappedStream, err := wrapped(context.Background(), agent.Model{ID: "model", Provider: "provider"}, agent.LlmContext{Messages: []agent.AgentMessage{}, Tools: []agent.ToolDefinition{}}, agent.StreamRequestOptions{Reasoning: agent.ThinkingOff, Signal: agent.Never()})
	if err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("inner stream function was not called")
	}
	id := recorder.LastTurnRequestID()
	if id == nil {
		t.Fatal("request was not recorded")
	}
	if _, err := wrappedStream.Result(); err != nil {
		t.Fatal(err)
	}
	if got := lastCommittedRequestID("", path); got == nil || *got != *id {
		t.Fatalf("last committed request id = %v, want %q", got, *id)
	}
}

func TestSemanticStreamTerminalEventThenCloseFailsUnresolvedRequest(t *testing.T) {
	path := filepath.Join(t.TempDir(), SemanticEdgesLedgerFilename)
	recorder := OpenSemanticEdgeRecorder(SemanticEdgeIdentity{SessionID: "session", LedgerPath: &path})
	message := agent.AssistantMessage{StopReason: agent.StopReasonStop}
	inner := agent.NewEventStream()
	inner.Push(agent.AssistantMessageEvent{Kind: "done", Message: &message})
	wrapped := WrapSemanticStreamFn(recorder, func(context.Context, agent.Model, agent.LlmContext, agent.StreamRequestOptions) (agent.ModelStream, error) {
		return inner, nil
	})
	stream, err := wrapped(context.Background(), agent.Model{ID: "model", Provider: "provider"}, agent.LlmContext{Messages: []agent.AgentMessage{}, Tools: []agent.ToolDefinition{}}, agent.StreamRequestOptions{Reasoning: agent.ThinkingOff, Signal: agent.Never()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.NextEvent(context.Background()); err != nil {
		t.Fatal(err)
	}
	stream.Close()
	rows, _, err := ReadSemanticEdgeLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	var last SemanticEdgeLedgerEvent
	if err := json.Unmarshal(rows[len(rows)-1], &last); err != nil {
		t.Fatal(err)
	}
	if last.Type != semanticEventRequestFailed {
		t.Fatalf("last event type = %q, want %q", last.Type, semanticEventRequestFailed)
	}
}

func TestWrapSemanticStreamFnFailsWhenProviderCallErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), SemanticEdgesLedgerFilename)
	recorder := OpenSemanticEdgeRecorder(SemanticEdgeIdentity{SessionID: "session", LedgerPath: &path})
	wantErr := errors.New("provider failed")
	wrapped := WrapSemanticStreamFn(recorder, func(context.Context, agent.Model, agent.LlmContext, agent.StreamRequestOptions) (agent.ModelStream, error) {
		return nil, wantErr
	})
	if _, err := wrapped(context.Background(), agent.Model{ID: "model", Provider: "provider"}, agent.LlmContext{Messages: []agent.AgentMessage{}, Tools: []agent.ToolDefinition{}}, agent.StreamRequestOptions{Reasoning: agent.ThinkingOff, Signal: agent.Never()}); !errors.Is(err, wantErr) {
		t.Fatalf("wrapped error = %v, want %v", err, wantErr)
	}
	rows, _, err := ReadSemanticEdgeLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("ledger events = %+v, want registration, start, failure", rows)
	}
	var last SemanticEdgeLedgerEvent
	if err := json.Unmarshal(rows[2], &last); err != nil {
		t.Fatal(err)
	}
	if last.Type != semanticEventRequestFailed {
		t.Fatalf("last event type = %q, want %q", last.Type, semanticEventRequestFailed)
	}
}

func TestSemanticTurnFingerprintIncludesLastMessageAndTools(t *testing.T) {
	context := agent.LlmContext{Messages: []agent.AgentMessage{}, Tools: []agent.ToolDefinition{}}
	model := agent.Model{ID: "model", Provider: "provider"}
	options := agent.StreamRequestOptions{Reasoning: agent.ThinkingOff, Signal: agent.Never()}
	initial := semanticTurnFingerprint(model, context, options)
	context.Messages = append(context.Messages, agent.AgentMessage{Role: "user", Content: []byte(`"one"`)})
	if got := semanticTurnFingerprint(model, context, options); got == initial {
		t.Fatal("fingerprint did not change with the last message")
	}
	withMessage := semanticTurnFingerprint(model, context, options)
	context.Tools = append(context.Tools, agent.ToolDefinition{Name: "tool"})
	if got := semanticTurnFingerprint(model, context, options); got == withMessage {
		t.Fatal("fingerprint did not change with tools")
	}
}
