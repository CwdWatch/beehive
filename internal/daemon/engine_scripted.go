package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// ScriptedEngine replays deterministic prompt responses for harnesses.
type ScriptedEngine struct {
	responses []json.RawMessage
	next      int
}

// NewScriptedEngine parses the faux-provider response script.
func NewScriptedEngine(script json.RawMessage) (*ScriptedEngine, error) {
	var payload struct {
		Responses []json.RawMessage `json:"responses"`
	}
	if err := json.Unmarshal(script, &payload); err != nil {
		return nil, fmt.Errorf("decode scripted engine: %w", err)
	}
	return &ScriptedEngine{responses: payload.Responses}, nil
}

// RunPrompt emits the scripted assistant response and completion in order.
func (e *ScriptedEngine) RunPrompt(ctx context.Context, request PromptRequest, emit func(EngineEvent) bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.next >= len(e.responses) {
		return fmt.Errorf("scripted engine has no response for prompt %d", e.next)
	}
	response := e.responses[e.next]
	e.next++
	var item struct {
		Text    string `json:"text"`
		DelayMS uint64 `json:"delayMs"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(response, &item); err != nil {
		return fmt.Errorf("decode scripted response: %w", err)
	}
	if item.DelayMS > 0 {
		timer := time.NewTimer(time.Duration(item.DelayMS) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	if item.Error != "" {
		return fmt.Errorf("%s", item.Error)
	}
	b, _ := json.Marshal(map[string]string{"text": item.Text})
	if !emit(EngineEvent{Type: "assistant_message", Payload: b}) {
		return context.Canceled
	}
	return nil
}

// RunCompaction reports that scripted runs have no compaction response.
func (e *ScriptedEngine) RunCompaction(context.Context, CompactionRequest) (CompactionOutcome, error) {
	return CompactionOutcome{Kind: "skipped", Message: "scripted compaction is not configured"}, nil
}

// RunSideQuestion returns an empty scripted answer.
func (e *ScriptedEngine) RunSideQuestion(ctx context.Context, request SideQuestionRequest, emit func(string) bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !emit("") {
		return "", context.Canceled
	}
	return "", nil
}

// AbortInFlightTurn is a no-op; the caller context controls scripted execution.
func (e *ScriptedEngine) AbortInFlightTurn() {}

// SetQueueModes is irrelevant to the deterministic single-threaded script.
func (e *ScriptedEngine) SetQueueModes(string, string) {}

var _ SessionEngine = (*ScriptedEngine)(nil)
