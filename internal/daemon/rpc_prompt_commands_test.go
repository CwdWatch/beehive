package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestRPCSessionCommandCancelledBeforeExecutionEmitsNothing(t *testing.T) {
	var output bytes.Buffer
	writer := NewLineWriter(&output)
	defer writer.Close()
	state := &RPCState{Session: NewRPCSession(nil, nil, writer)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := runRPCSessionCommand(ctx, state, &RPCEngineHandle{Engine: &core.SessionEngine{}}, core.SessionSlashCommand{Name: "compact"}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	writer.Drain()
	if output.Len() != 0 {
		t.Fatalf("cancelled command emitted %q", output.String())
	}
}

func TestWriteRPCCommandRowEmitsOrderedCustomMessagePair(t *testing.T) {
	var output bytes.Buffer
	writer := NewLineWriter(&output)
	defer writer.Close()
	session := NewRPCSession(nil, nil, writer)
	state := &RPCState{Session: session}
	row := types.CustomMessage{CustomType: "session_slash_command", Display: true, Timestamp: 42}
	session.SetPromptResponsePending(true)
	writeRPCCommandRow(state, row)
	writer.Write(map[string]any{"type": "response"})
	session.FlushConnectionEvents()
	writer.Drain()
	lines := bytes.Split(bytes.TrimSpace(output.Bytes()), []byte("\n"))
	if len(lines) != 3 {
		t.Fatalf("got %d frames, want response and start/end pair: %s", len(lines), output.String())
	}
	var response, start, end map[string]any
	if err := json.Unmarshal(lines[0], &response); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(lines[1], &start); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(lines[2], &end); err != nil {
		t.Fatal(err)
	}
	if response["type"] != "response" {
		t.Fatalf("prompt response was not flushed before events: %s", lines[0])
	}
	if start["type"] != "message_start" || end["type"] != "message_end" {
		t.Fatalf("event order = %q, %q; want message_start, message_end", start["type"], end["type"])
	}
	message, _ := start["message"].(map[string]any)
	if message["role"] != "custom" || message["customType"] != "session_slash_command" {
		t.Fatalf("unexpected custom message payload: %#v", message)
	}
}

func TestRPCQueuePumpResumeClearsSuspension(t *testing.T) {
	state := &RPCState{}
	state.PumpSuspended.Store(true)
	resumeRPCQueuePump(state)
	if state.PumpSuspended.Load() {
		t.Fatal("resumeRPCQueuePump left the pump suspended")
	}
}

func TestDrainRPCSessionContinuationWithoutContinuationIsNoop(t *testing.T) {
	if err := drainRPCSessionContinuation(context.Background(), nil, nil, nil); err != nil {
		t.Fatalf("nil continuation returned error: %v", err)
	}
}

type refinementFrameWriter chan []byte

func (w refinementFrameWriter) Write(data []byte) (int, error) {
	w <- append([]byte(nil), data...)
	return len(data), nil
}

func TestRPCRefinementClosedResultReportsFailure(t *testing.T) {
	frames := make(refinementFrameWriter, 1)
	writer := NewLineWriter(frames)
	defer writer.Close()
	engine := &core.SessionEngine{}
	state := &RPCState{Session: NewRPCSession(&RPCEngineHandle{Engine: engine}, nil, writer)}
	pending := make(chan core.RPCRefinementResult)
	close(pending)
	startRPCRefinementResult(state, engine, pending)
	select {
	case frame := <-frames:
		var event map[string]any
		if err := json.Unmarshal(frame, &event); err != nil {
			t.Fatal(err)
		}
		if event["type"] != "refine_failed" || event["error"] == "" {
			t.Fatalf("unexpected refinement event: %#v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("closed refinement result did not emit a failure")
	}
}
