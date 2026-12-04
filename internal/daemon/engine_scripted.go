package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// ScriptedEngine replays deterministic prompt responses for harnesses.
type ScriptedEngine struct {
	mu        sync.Mutex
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
	e.mu.Lock()
	index := e.next
	e.next++
	var response json.RawMessage
	if index < len(e.responses) {
		response = e.responses[index]
	}
	e.mu.Unlock()
	text := "echo: " + request.Message
	var item struct {
		Text    string `json:"text"`
		DelayMS uint64 `json:"delayMs"`
		Error   string `json:"error"`
	}
	if len(response) > 0 {
		var direct string
		if json.Unmarshal(response, &direct) == nil {
			item.Text = direct
		} else if err := json.Unmarshal(response, &item); err != nil {
			return fmt.Errorf("decode scripted response: %w", err)
		}
		if item.DelayMS > 60_000 {
			item.DelayMS = 60_000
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
		text = item.Text
	}
	accepted := request.CustomMessage
	kind := "user_message"
	if len(accepted) == 0 {
		accepted, _ = json.Marshal(map[string]any{"role": "user", "content": request.Message, "timestamp": time.Now().UnixMilli()})
	} else {
		kind = "custom_message"
	}
	if !emit(EngineEvent{Type: kind, Payload: accepted}) {
		return context.Canceled
	}
	for _, row := range request.Batch {
		b, _ := json.Marshal(map[string]any{"role": "user", "content": row.Text, "timestamp": time.Now().UnixMilli()})
		if !emit(EngineEvent{Type: "user_message", Payload: b}) {
			return context.Canceled
		}
	}
	if !emit(EngineEvent{Type: "assistant_update", Payload: json.RawMessage(`{"role":"assistant","content":""}`)}) {
		return context.Canceled
	}
	assistant, _ := json.Marshal(map[string]any{"role": "assistant", "content": text, "provider": "scripted", "model": "faux-1", "usage": map[string]any{"input": 120, "output": 8, "cacheRead": 0, "cacheWrite": 0, "totalTokens": 128}, "timestamp": time.Now().UnixMilli()})
	if !emit(EngineEvent{Type: "assistant_message", Payload: assistant}) {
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
