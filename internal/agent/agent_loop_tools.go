package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

type ExecutedToolCallBatch struct {
	Messages  []ToolResultMessage
	Terminate bool
}
type toolOutcome struct {
	complete bool
	call     ToolCall
	result   AgentToolResult
	isError  bool
	message  ToolResultMessage
	err      error
}

func FindTool(tools []AgentTool, name string) AgentTool {
	for _, tool := range tools {
		if tool.Name() == name {
			return tool
		}
	}
	for _, tool := range tools {
		if tool.AcceptsAlias(name) {
			return tool
		}
	}
	return nil
}

func ExecuteToolCalls(ctx context.Context, current AgentContext, assistant AssistantMessage, config *AgentLoopConfig, calls []ToolCall, signal AbortSignal, emit AgentEventSink) (ExecutedToolCallBatch, error) {
	sequential := config.ToolExecution == ToolExecutionSequential
	for _, call := range calls {
		if tool := FindTool(current.Tools, call.Name); tool != nil {
			if mode, ok := tool.ExecutionMode(); ok && mode == ToolExecutionSequential {
				sequential = true
			}
		}
	}
	results := make([]toolOutcome, len(calls))
	if sequential {
		for i, call := range calls {
			if signal.IsAborted() {
				break
			}
			results[i] = executeOneTool(ctx, current, assistant, config, call, signal, emit)
		}
	} else {
		var wg sync.WaitGroup
		for i, call := range calls {
			if signal.IsAborted() {
				break
			}
			wg.Add(1)
			go func(i int, c ToolCall) {
				defer wg.Done()
				results[i] = executeOneTool(ctx, current, assistant, config, c, signal, emit)
			}(i, call)
		}
		wg.Wait()
	}
	out := ExecutedToolCallBatch{Messages: []ToolResultMessage{}}
	for _, outcome := range results {
		if !outcome.complete {
			continue
		}
		if outcome.err != nil {
			return out, outcome.err
		}
		if outcome.message.ToolCallID == "" {
			continue
		}
		if config.ToolResultLanding != nil {
			config.ToolResultLanding(&outcome.message, current.Messages, out.Messages, config.Model)
		}
		if emit != nil {
			m := AgentMessage{Role: "toolResult", ToolResult: &outcome.message, Timestamp: outcome.message.Timestamp}
			if err := emit(AgentEvent{Kind: "messageStart", Message: &m}); err != nil {
				return out, err
			}
			if err := emit(AgentEvent{Kind: "messageEnd", Message: &m}); err != nil {
				return out, err
			}
		}
		out.Messages = append(out.Messages, outcome.message)
		if outcome.result.Terminate != nil && *outcome.result.Terminate {
			out.Terminate = true
		}
	}
	return out, nil
}

func executeOneTool(ctx context.Context, current AgentContext, assistant AssistantMessage, config *AgentLoopConfig, call ToolCall, signal AbortSignal, emit AgentEventSink) toolOutcome {
	args := any(map[string]any{})
	if len(call.Arguments) > 0 {
		if err := json.Unmarshal(call.Arguments, &args); err != nil {
			if emit != nil {
				raw := any(string(call.Arguments))
				_ = emit(AgentEvent{Kind: "toolExecutionStart", ToolCallID: call.ID, ToolName: call.Name, Args: raw})
			}
			return finishTool(call, AgentToolErrorResult(err.Error()), true, emit, args)
		}
	}
	if emit != nil {
		if err := emit(AgentEvent{Kind: "toolExecutionStart", ToolCallID: call.ID, ToolName: call.Name, Args: args}); err != nil {
			return toolOutcome{err: err}
		}
	}
	tool := FindTool(current.Tools, call.Name)
	if tool == nil {
		return finishTool(call, AgentToolErrorResult(fmt.Sprintf("Tool %s not found", call.Name)), true, emit, args)
	}
	if prepared, ok := tool.PrepareArguments(args); ok {
		args = prepared
	}
	schema, ok := tool.Parameters().(map[string]any)
	if !ok {
		return finishTool(call, AgentToolErrorResult("Tool schema must be an object"), true, emit, args)
	}
	validated, err := ValidateToolArguments(call.Name, schema, args)
	if err != nil {
		return finishTool(call, AgentToolErrorResult(err.Error()), true, emit, args)
	}
	args = validated
	if config.BeforeToolCall != nil {
		before, err := RaceWithOptionalAbort(ctx, func(opctx context.Context) (*BeforeToolCallResult, error) {
			return config.BeforeToolCall(opctx, BeforeToolCallContext{AssistantMessage: assistant, ToolCall: call, Args: args, Context: cloneAgentContext(current)}, signal)
		}, &signal)
		if err != nil {
			return finishTool(call, AgentToolErrorResult(err.Error()), true, emit, args)
		}
		if before != nil && before.Block {
			reason := "Tool execution was blocked"
			if before.Reason != nil {
				reason = *before.Reason
			}
			return finishTool(call, AgentToolErrorResult(reason), true, emit, args)
		}
	}
	started := time.Now()
	updatesErr := make(chan error, 1)
	accepting := atomic.Bool{}
	accepting.Store(true)
	heartbeatDone := make(chan struct{})
	if emit != nil {
		go func() {
			after := time.Duration(config.ToolProgress.AfterMS) * time.Millisecond
			every := time.Duration(config.ToolProgress.EveryMS) * time.Millisecond
			if every <= 0 {
				every = time.Minute
			}
			timer := time.NewTimer(after)
			defer timer.Stop()
			for {
				select {
				case <-heartbeatDone:
					return
				case <-signal.Aborted():
					return
				case <-timer.C:
					elapsed := uint64(time.Since(started).Milliseconds())
					if err := emit(AgentEvent{Kind: "toolExecutionProgress", ToolCallID: call.ID, ToolName: call.Name, ElapsedMS: elapsed}); err != nil {
						select {
						case updatesErr <- err:
						default:
						}
					}
					timer.Reset(every)
				}
			}
		}()
	}
	onUpdate := func(partial AgentToolResult) {
		if !accepting.Load() || signal.IsAborted() || emit == nil {
			return
		}
		result := partial
		if err := emit(AgentEvent{Kind: "toolExecutionUpdate", ToolCallID: call.ID, ToolName: call.Name, Args: args, PartialResult: &result}); err != nil {
			select {
			case updatesErr <- err:
			default:
			}
		}
	}
	type toolExecutionResult struct {
		result AgentToolResult
		err    error
	}
	executionCtx, executionCancel := context.WithCancel(ctx)
	executionDone := make(chan toolExecutionResult, 1)
	go func() {
		r, e := tool.Execute(executionCtx, call.ID, args, signal, onUpdate)
		executionDone <- toolExecutionResult{r, e}
	}()
	var result AgentToolResult
	var execErr error
	select {
	case completed := <-executionDone:
		result, execErr = completed.result, completed.err
	case <-signal.Aborted():
		executionCancel()
		execErr = AbortedError{}
		result = AgentToolErrorResult("Tool execution aborted")
	case <-ctx.Done():
		executionCancel()
		execErr = ctx.Err()
	}
	executionCancel()
	accepting.Store(false)
	close(heartbeatDone)
	isError := false
	if execErr != nil {
		if signal.IsAborted() || IsAbortError(execErr) {
			result = AgentToolErrorResult("Tool execution aborted")
		} else {
			result = AgentToolErrorResult(execErr.Error())
		}
		isError = true
	}
	if config.AfterToolCall != nil {
		override, hookErr := config.AfterToolCall(ctx, AfterToolCallContext{AssistantMessage: assistant, ToolCall: call, Args: args, Result: result, IsError: isError, Context: cloneAgentContext(current)}, signal)
		if hookErr != nil {
			result = AgentToolErrorResult(hookErr.Error())
			isError = true
		} else if override != nil {
			if override.Content != nil {
				result.Content = override.Content
			}
			if override.Details != nil {
				result.Details = override.Details
			}
			if override.IsError != nil {
				isError = *override.IsError
			}
			if override.Terminate != nil {
				result.Terminate = override.Terminate
			}
		}
	}
	select {
	case hookErr := <-updatesErr:
		result = AgentToolErrorResult(hookErr.Error())
		isError = true
	default:
	}
	return finishTool(call, result, isError, emit, args)
}
func immediateToolOutcome(call ToolCall, result AgentToolResult, isError bool) toolOutcome {
	return toolOutcome{complete: true, call: call, result: result, isError: isError, message: CreateToolResultMessage(call, result, isError)}
}
func finishTool(call ToolCall, result AgentToolResult, isError bool, emit AgentEventSink, args any) toolOutcome {
	if len(result.Content) == 0 {
		result.Content = []ToolResultContent{ToolResultText("")}
	}
	msg := CreateToolResultMessage(call, result, isError)
	if emit != nil {
		copyResult := result
		if err := emit(AgentEvent{Kind: "toolExecutionEnd", ToolCallID: call.ID, ToolName: call.Name, Args: args, Result: &copyResult, IsError: isError}); err != nil {
			return toolOutcome{err: err}
		}
	}
	return toolOutcome{complete: true, call: call, result: result, isError: isError, message: msg}
}
func AgentToolErrorResult(message string) AgentToolResult {
	return AgentToolResult{Content: []ToolResultContent{ToolResultText(message)}, Details: map[string]any{}}
}
