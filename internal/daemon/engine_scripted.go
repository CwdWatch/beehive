package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// ScriptedEngine replays deterministic responses for verification sessions.
type ScriptedEngine struct {
	mu            sync.Mutex
	responses     []json.RawMessage
	sideResponses []json.RawMessage
	compactRuns   []json.RawMessage
	branchRuns    []json.RawMessage
	responseIndex int
	sideIndex     int
	compactIndex  int
	branchIndex   int
	sideRetry     scriptedRetry
	goal          *scriptedGoal
	model         json.RawMessage
}

type scriptedRetry struct {
	Enabled     bool   `json:"enabled"`
	MaxRetries  uint32 `json:"maxRetries"`
	BaseDelayMS uint64 `json:"baseDelayMs"`
	MaxDelayMS  uint64 `json:"maxRetryDelayMs"`
}

type scriptedGoal struct {
	State              json.RawMessage
	Message            string
	EmitUpdateOnPrompt bool
}

// NewScriptedEngine parses the faux-provider script. Unknown or omitted fields are ignored.
func NewScriptedEngine(script json.RawMessage) (*ScriptedEngine, error) {
	var payload struct {
		Responses    []json.RawMessage `json:"responses"`
		SideQuestion *struct {
			Responses []json.RawMessage `json:"responses"`
			Retry     json.RawMessage   `json:"retry"`
		} `json:"sideQuestion"`
		Compaction *struct {
			Responses []json.RawMessage `json:"responses"`
		} `json:"compaction"`
		BranchSummary *struct {
			Responses []json.RawMessage `json:"responses"`
		} `json:"branchSummary"`
		Goal  json.RawMessage `json:"goal"`
		Model json.RawMessage `json:"model"`
	}
	if err := json.Unmarshal(script, &payload); err != nil {
		return nil, fmt.Errorf("decode scripted engine: %w", err)
	}
	e := &ScriptedEngine{responses: payload.Responses, model: payload.Model}
	if payload.SideQuestion != nil {
		e.sideResponses = payload.SideQuestion.Responses
		if len(payload.SideQuestion.Retry) == 0 {
			e.sideRetry = scriptedRetry{Enabled: true, MaxRetries: 3, BaseDelayMS: 2_000, MaxDelayMS: 60_000}
		} else {
			e.sideRetry = scriptedRetry{Enabled: true}
			if err := json.Unmarshal(payload.SideQuestion.Retry, &e.sideRetry); err != nil {
				return nil, fmt.Errorf("decode scripted side-question retry policy: %w", err)
			}
		}
	}
	if payload.Compaction != nil {
		e.compactRuns = payload.Compaction.Responses
	}
	if payload.BranchSummary != nil {
		e.branchRuns = payload.BranchSummary.Responses
	}
	if len(payload.Goal) != 0 && string(payload.Goal) != "null" {
		var fixture struct {
			State      json.RawMessage `json:"state"`
			Status     string          `json:"status"`
			Objective  string          `json:"objective"`
			Message    string          `json:"message"`
			EmitUpdate bool            `json:"emitUpdateOnPrompt"`
		}
		if err := json.Unmarshal(payload.Goal, &fixture); err != nil {
			return nil, fmt.Errorf("decode scripted goal: %w", err)
		}
		state := fixture.State
		if len(state) == 0 {
			state, _ = json.Marshal(map[string]any{"active": fixture.Status == "active", "status": nonemptyOr(fixture.Status, "idle"), "objective": fixture.Objective, "continuationsUsed": 0})
		}
		message := fixture.Message
		if message == "" {
			message = "[goal: continuation]\n\n" + fixture.Objective
		}
		e.goal = &scriptedGoal{State: state, Message: message, EmitUpdateOnPrompt: fixture.EmitUpdate}
	}
	return e, nil
}

func nonemptyOr(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func (e *ScriptedEngine) nextResponse(responses []json.RawMessage, index *int) json.RawMessage {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(responses) == 0 {
		return nil
	}
	current := *index % len(responses)
	*index++
	return append(json.RawMessage(nil), responses[current]...)
}

func scriptObject(raw json.RawMessage) map[string]json.RawMessage {
	var value map[string]json.RawMessage
	_ = json.Unmarshal(raw, &value)
	return value
}

func scriptString(fields map[string]json.RawMessage, key string) string {
	var value string
	_ = json.Unmarshal(fields[key], &value)
	return value
}

func scriptBool(fields map[string]json.RawMessage, key string) bool {
	var value bool
	_ = json.Unmarshal(fields[key], &value)
	return value
}

func scriptUint(fields map[string]json.RawMessage, key string) uint64 {
	var value uint64
	_ = json.Unmarshal(fields[key], &value)
	return value
}

func emitScriptEvent(emit func(EngineEvent) bool, kind string, value any) bool {
	payload, err := json.Marshal(value)
	return err == nil && emit(EngineEvent{Type: kind, Payload: payload})
}

func waitScriptDelay(ctx context.Context, milliseconds uint64) error {
	if milliseconds > 60_000 {
		milliseconds = 60_000
	}
	if milliseconds == 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(time.Duration(milliseconds) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func scriptedUsage() map[string]any {
	return map[string]any{"input": 120, "output": 8, "cacheRead": 0, "cacheWrite": 0, "totalTokens": 128, "cost": map[string]any{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "total": 0}}
}

// RunPrompt emits the scripted assistant response and the same lifecycle events as a real run.
func (e *ScriptedEngine) RunPrompt(ctx context.Context, request PromptRequest, emit func(EngineEvent) bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	response := e.nextResponse(e.responses, &e.responseIndex)
	text := "echo: " + request.Message
	fields := scriptObject(response)
	if len(response) != 0 {
		if err := json.Unmarshal(response, &text); err != nil {
			text = scriptString(fields, "text")
			if delay := scriptUint(fields, "delayMs"); delay != 0 {
				if err := waitScriptDelay(ctx, delay); err != nil {
					return err
				}
			}
			if message := scriptString(fields, "error"); message != "" {
				return fmt.Errorf("%s", message)
			}
		}
	}
	var runMessages []json.RawMessage
	for _, row := range request.ParkedRows {
		if !emitScriptEvent(emit, "custom_message", map[string]json.RawMessage{"message": row}) {
			return context.Canceled
		}
		runMessages = append(runMessages, append(json.RawMessage(nil), row...))
	}
	now := time.Now().UnixMilli()
	accepted := append(json.RawMessage(nil), request.CustomMessage...)
	kind := "custom_message"
	if len(accepted) == 0 {
		kind = "user_message"
		content := any(request.Message)
		if len(request.Images) != 0 {
			blocks := []any{map[string]any{"type": "text", "text": request.Message}}
			for _, image := range request.Images {
				var block map[string]any
				if json.Unmarshal(image, &block) == nil {
					block["type"] = "image"
					blocks = append(blocks, block)
				}
			}
			content = blocks
		}
		accepted, _ = json.Marshal(map[string]any{"role": "user", "content": content, "timestamp": now})
	}
	if !emitScriptEvent(emit, kind, map[string]json.RawMessage{"message": accepted}) {
		return context.Canceled
	}
	runMessages = append(runMessages, accepted)
	for _, row := range request.Batch {
		content := any(row.Text)
		if len(row.Images) != 0 {
			blocks := []any{map[string]any{"type": "text", "text": row.Text}}
			for _, image := range row.Images {
				var block map[string]any
				if json.Unmarshal(image, &block) == nil {
					block["type"] = "image"
					blocks = append(blocks, block)
				}
			}
			content = blocks
		}
		payload, _ := json.Marshal(map[string]any{"role": "user", "content": content, "timestamp": now})
		if !emitScriptEvent(emit, "user_message", map[string]json.RawMessage{"message": payload}) {
			return context.Canceled
		}
		runMessages = append(runMessages, payload)
	}
	if e.goal != nil && e.goal.EmitUpdateOnPrompt {
		if !emitScriptEvent(emit, "goal_update", map[string]json.RawMessage{"goal": e.goal.State}) {
			return context.Canceled
		}
	}
	usage := scriptedUsage()
	assistant := map[string]any{"role": "assistant", "content": "", "provider": "scripted", "model": "faux-1", "usage": usage, "timestamp": now}
	if !emitScriptEvent(emit, "assistant_update", map[string]any{"message": assistant, "streamEvent": map[string]any{"type": "start"}}) {
		return context.Canceled
	}
	var toolCalls []json.RawMessage
	_ = json.Unmarshal(fields["toolCalls"], &toolCalls)
	finalContent := any(text)
	toolResults := make([]json.RawMessage, 0, len(toolCalls))
	if len(toolCalls) != 0 {
		blocks := []any{map[string]any{"type": "text", "text": text}}
		for _, raw := range toolCalls {
			call := scriptObject(raw)
			var id any
			_ = json.Unmarshal(call["toolCallId"], &id)
			if id != nil {
				blocks = append(blocks, map[string]any{"type": "toolCall", "id": id, "name": nonemptyOr(scriptString(call, "toolName"), "scripted_tool"), "arguments": call["args"]})
			}
		}
		finalContent = blocks
	}
	finalMessage, _ := json.Marshal(map[string]any{"role": "assistant", "content": finalContent, "provider": "scripted", "model": "faux-1", "usage": usage, "timestamp": now})
	if !emitScriptEvent(emit, "assistant_message", map[string]json.RawMessage{"message": finalMessage}) {
		return context.Canceled
	}
	for _, raw := range toolCalls {
		call := scriptObject(raw)
		var id string
		_ = json.Unmarshal(call["toolCallId"], &id)
		if id == "" {
			continue
		}
		name := nonemptyOr(scriptString(call, "toolName"), "scripted_tool")
		isError := scriptBool(call, "isError")
		var args any
		_ = json.Unmarshal(call["args"], &args)
		result, _ := json.Marshal(map[string]any{"content": []any{map[string]any{"type": "text", "text": call["result"]}}, "details": nil, "isError": isError})
		if !emitScriptEvent(emit, "tool_execution_start", map[string]any{"toolCallId": id, "toolName": name, "args": args}) {
			return context.Canceled
		}
		if delay := scriptUint(call, "delayMs"); delay > 0 {
			if err := waitScriptDelay(ctx, delay); err != nil {
				return err
			}
		}
		if !emitScriptEvent(emit, "tool_execution_end", map[string]any{"toolCallId": id, "result": json.RawMessage(result), "isError": isError}) {
			return context.Canceled
		}
		toolResult, _ := json.Marshal(map[string]any{"role": "toolResult", "toolCallId": id, "toolName": name, "content": []any{map[string]any{"type": "text", "text": call["result"]}}, "isError": isError, "timestamp": now})
		if !emitScriptEvent(emit, "tool_result_message", map[string]json.RawMessage{"message": toolResult}) {
			return context.Canceled
		}
		toolResults = append(toolResults, toolResult)
	}
	if !emitScriptEvent(emit, "turn_end", map[string]any{"message": json.RawMessage(finalMessage), "toolResults": toolResults}) {
		return context.Canceled
	}
	runMessages = append(runMessages, finalMessage)
	runMessages = append(runMessages, toolResults...)
	if !emitScriptEvent(emit, "agent_end", map[string]any{"messages": runMessages, "aborted": false}) {
		return context.Canceled
	}
	return nil
}

// RunCompaction replays the scripted compaction fixture.
func (e *ScriptedEngine) RunCompaction(ctx context.Context, _ CompactionRequest) (CompactionOutcome, error) {
	if err := ctx.Err(); err != nil {
		return CompactionOutcome{Kind: "aborted"}, nil
	}
	raw := e.nextResponse(e.compactRuns, &e.compactIndex)
	if len(raw) == 0 {
		return CompactionOutcome{Kind: "skipped", Message: "scripted compaction is not configured"}, nil
	}
	fields := scriptObject(raw)
	if message := scriptString(fields, "error"); message != "" {
		if scriptBool(fields, "skipped") {
			return CompactionOutcome{Kind: "skipped", Message: message}, nil
		}
		return CompactionOutcome{Kind: "failed", Error: message}, nil
	}
	var summary string
	_ = json.Unmarshal(fields["summary"], &summary)
	var usage, details json.RawMessage
	usage = fields["usage"]
	details = fields["details"]
	result, _ := json.Marshal(map[string]any{"summary": summary, "firstKeptEntryId": scriptString(fields, "firstKeptEntryId"), "tokensBefore": scriptUint(fields, "tokensBefore"), "details": json.RawMessage(details), "usage": json.RawMessage(usage)})
	entry, _ := json.Marshal(map[string]any{"summary": summary, "firstKeptEntryId": scriptString(fields, "firstKeptEntryId"), "tokensBefore": scriptUint(fields, "tokensBefore"), "details": json.RawMessage(details), "usage": json.RawMessage(usage)})
	return CompactionOutcome{Kind: "compacted", Run: &CompactionRun{Result: result, Entry: entry, Usage: usage}}, nil
}

// RunSideQuestion replays one provider result and honors the configured retry policy.
func (e *ScriptedEngine) RunSideQuestion(ctx context.Context, request SideQuestionRequest, emit func(string) bool) (string, error) {
	for attempt := uint32(0); ; attempt++ {
		raw := e.nextResponse(e.sideResponses, &e.sideIndex)
		fields := scriptObject(raw)
		if delay := scriptUint(fields, "delayMs"); delay > 0 {
			if err := waitScriptDelay(ctx, delay); err != nil {
				return "", err
			}
		}
		if message := scriptString(fields, "error"); message != "" {
			if attempt >= e.sideRetry.MaxRetries || !e.sideRetry.Enabled {
				return "", fmt.Errorf("%s", message)
			}
			delay := scriptUint(fields, "retryAfterMs")
			if delay == 0 {
				delay = e.sideRetry.BaseDelayMS << min(attempt, 20)
			}
			if e.sideRetry.MaxDelayMS > 0 && delay > e.sideRetry.MaxDelayMS {
				delay = e.sideRetry.MaxDelayMS
			}
			if err := waitScriptDelay(ctx, delay); err != nil {
				return "", err
			}
			continue
		}
		answer := scriptString(fields, "text")
		if len(raw) == 0 {
			answer = ""
		}
		if !emit(answer) {
			return "", context.Canceled
		}
		return answer, nil
	}
}

// RunBranchSummary replays the scripted summary fixture.
func (e *ScriptedEngine) RunBranchSummary(ctx context.Context, _ BranchSummaryRequest) BranchSummaryOutcome {
	if err := ctx.Err(); err != nil {
		return BranchSummaryOutcome{Kind: "aborted"}
	}
	raw := e.nextResponse(e.branchRuns, &e.branchIndex)
	if len(raw) == 0 {
		return BranchSummaryOutcome{Kind: "failed", Error: "scripted branch summary is not configured"}
	}
	fields := scriptObject(raw)
	if message := scriptString(fields, "error"); message != "" {
		return BranchSummaryOutcome{Kind: "failed", Error: message}
	}
	run, _ := json.Marshal(BranchSummaryRun{Summary: scriptString(fields, "summary"), Usage: fields["usage"], Details: fields["details"], Entry: fields["entry"]})
	var value BranchSummaryRun
	_ = json.Unmarshal(run, &value)
	return BranchSummaryOutcome{Kind: "complete", Run: &value}
}

func (e *ScriptedEngine) ModelMetadata() any {
	if len(e.model) == 0 || string(e.model) == "null" {
		return nil
	}
	return json.RawMessage(e.model)
}

func (e *ScriptedEngine) GoalStateValue() any {
	if e.goal == nil {
		return map[string]any{"status": "idle", "active": false}
	}
	return json.RawMessage(e.goal.State)
}

func (e *ScriptedEngine) MintPostCompactionGoalContinuation(context.Context) (*GoalContinuation, error) {
	if e.goal == nil {
		return nil, nil
	}
	var state map[string]json.RawMessage
	_ = json.Unmarshal(e.goal.State, &state)
	custom, _ := json.Marshal(map[string]any{"role": "custom", "customType": "goal_context", "content": e.goal.Message, "display": true, "details": map[string]any{"kind": "continuation", "objective": state["objective"]}, "timestamp": time.Now().UnixMilli()})
	goalUpdate := append(json.RawMessage(nil), e.goal.State...)
	return &GoalContinuation{Request: PromptRequest{Message: e.goal.Message, Source: "user", CustomMessage: custom}, GoalUpdate: goalUpdate}, nil
}

// RebuildSessionContext is a no-op because scripted engines retain no durable context.
func (e *ScriptedEngine) RebuildSessionContext([]types.FileEntry, core.GoalBranchReload) error {
	return nil
}

func (e *ScriptedEngine) rebuildSessionContextIfCurrent(entries []types.FileEntry, reload core.GoalBranchReload, current func() bool) error {
	if !current() {
		return errEngineSessionReplaced
	}
	return e.RebuildSessionContext(entries, reload)
}

// AbortInFlightTurn is a no-op; the context controls scripted execution.
func (e *ScriptedEngine) AbortInFlightTurn() {}

// SetQueueModes is irrelevant to deterministic scripts.
func (e *ScriptedEngine) SetQueueModes(string, string) {}

var _ SessionEngine = (*ScriptedEngine)(nil)
