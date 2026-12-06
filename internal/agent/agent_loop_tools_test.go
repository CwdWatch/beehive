package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type delayedTool struct{}

func (delayedTool) Name() string                             { return "delay" }
func (delayedTool) Description() string                      { return "test delay" }
func (delayedTool) Parameters() any                          { return map[string]any{"type": "object"} }
func (delayedTool) PrepareArguments(v any) (any, bool)       { return nil, false }
func (delayedTool) AcceptsAlias(string) bool                 { return false }
func (delayedTool) ExecutionMode() (ToolExecutionMode, bool) { return "", false }
func (delayedTool) Execute(ctx context.Context, id string, _ any, _ AbortSignal, _ AgentToolUpdateCallback) (AgentToolResult, error) {
	if id == "slow" {
		select {
		case <-ctx.Done():
			return AgentToolResult{}, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	return AgentToolResult{Content: []ToolResultContent{ToolResultText(id)}}, nil
}
func TestToolCompletionWaitsForInFlightHeartbeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			prepared := PreparedToolCall{ToolCall: ToolCall{ID: "slow", Name: "delay"}, Tool: delayedTool{}}
			_ = executePreparedToolCall(ctx, prepared, ToolProgressCadence{AfterMS: 1}, Never(), func(AgentEvent) error {
				close(started)
				<-release
				return nil
			})
		}()
		<-started
		cancel()
		synctest.Wait()
		select {
		case <-done:
			t.Error("tool finished before the in-flight heartbeat")
		default:
		}
		close(release)
		<-done
	})
}

func TestParallelToolCompletionAndResultEventsHaveSeparateOrdering(t *testing.T) {
	model := Model{ID: "m", API: "a", Provider: "p"}
	config := NewAgentLoopConfig(model, DefaultConvertToLlm())
	current := AgentContext{Tools: []AgentTool{delayedTool{}}}
	assistant := AssistantMessage{}
	calls := []ToolCall{{ID: "slow", Name: "delay", Arguments: json.RawMessage(`{}`)}, {ID: "fast", Name: "delay", Arguments: json.RawMessage(`{}`)}}
	var mu sync.Mutex
	var endIDs, resultIDs []string
	var starts []string
	emit := func(event AgentEvent) error {
		mu.Lock()
		defer mu.Unlock()
		switch event.Kind {
		case "toolExecutionStart":
			starts = append(starts, event.ToolCallID)
		case "toolExecutionEnd":
			endIDs = append(endIDs, event.ToolCallID)
		case "messageEnd":
			if event.Message != nil && event.Message.ToolResult != nil {
				resultIDs = append(resultIDs, event.Message.ToolResult.ToolCallID)
			}
		}
		return nil
	}
	batch, err := ExecuteToolCalls(context.Background(), current, assistant, &config, calls, Never(), emit)
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.Messages) != 2 {
		t.Fatalf("messages=%d", len(batch.Messages))
	}
	if !reflect.DeepEqual(starts, []string{"slow", "fast"}) {
		t.Fatalf("start order=%v", starts)
	}
	if !reflect.DeepEqual(endIDs, []string{"fast", "slow"}) {
		t.Fatalf("completion order=%v", endIDs)
	}
	if !reflect.DeepEqual(resultIDs, []string{"slow", "fast"}) {
		t.Fatalf("result order=%v", resultIDs)
	}
}
