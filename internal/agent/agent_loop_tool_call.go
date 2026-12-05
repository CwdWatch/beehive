package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"
)

type PreparedToolCall struct {
	ToolCall ToolCall
	Tool     AgentTool
	Args     any
}
type Preparation struct {
	Prepared *PreparedToolCall
	Result   AgentToolResult
	IsError  bool
}
type ExecutedToolCallOutcome struct {
	Result  AgentToolResult
	IsError bool
}
type FinalizedToolCallOutcome struct {
	ToolCall ToolCall
	Result   AgentToolResult
	IsError  bool
}

// prepareToolCall resolves aliases, normalizes and validates arguments, then runs the before hook.
func prepareToolCall(ctx context.Context, current AgentContext, assistant AssistantMessage, call ToolCall, config *AgentLoopConfig, signal AbortSignal) Preparation {
	tool := FindTool(current.Tools, call.Name)
	if tool == nil {
		return Preparation{Result: AgentToolErrorResult(fmt.Sprintf("Tool %s not found", call.Name)), IsError: true}
	}
	args := any(map[string]any{})
	if len(call.Arguments) > 0 {
		if err := json.Unmarshal(call.Arguments, &args); err != nil {
			return Preparation{Result: AgentToolErrorResult(err.Error()), IsError: true}
		}
	}
	if prepared, ok := tool.PrepareArguments(args); ok {
		args = prepared
	}
	schema, ok := tool.Parameters().(map[string]any)
	if !ok {
		return Preparation{Result: AgentToolErrorResult("Tool schema must be an object"), IsError: true}
	}
	validated, err := ValidateToolArguments(call.Name, schema, args)
	if err != nil {
		return Preparation{Result: AgentToolErrorResult(err.Error()), IsError: true}
	}
	args = validated
	if config.BeforeToolCall != nil {
		before, err := RaceWithOptionalAbort(ctx, func(opctx context.Context) (*BeforeToolCallResult, error) {
			return config.BeforeToolCall(opctx, BeforeToolCallContext{AssistantMessage: assistant, ToolCall: call, Args: args, Context: cloneAgentContext(current)}, signal)
		}, &signal)
		if err != nil {
			return Preparation{Result: AgentToolErrorResult(err.Error()), IsError: true}
		}
		if before != nil && before.Block {
			reason := "Tool execution was blocked"
			if before.Reason != nil {
				reason = *before.Reason
			}
			return Preparation{Result: AgentToolErrorResult(reason), IsError: true}
		}
	}
	return Preparation{Prepared: &PreparedToolCall{ToolCall: call, Tool: tool, Args: args}}
}

func executePreparedToolCall(ctx context.Context, prepared PreparedToolCall, cadence ToolProgressCadence, signal AbortSignal, emit AgentEventSink) ExecutedToolCallOutcome {
	started := time.Now()
	updatesErr := make(chan error, 1)
	accepting := atomic.Bool{}
	accepting.Store(true)
	heartbeatDone := make(chan struct{})
	if emit != nil {
		go func() {
			after := time.Duration(cadence.AfterMS) * time.Millisecond
			every := time.Duration(cadence.EveryMS) * time.Millisecond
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
					if err := emit(AgentEvent{Kind: "toolExecutionProgress", ToolCallID: prepared.ToolCall.ID, ToolName: prepared.Tool.Name(), ElapsedMS: elapsed}); err != nil {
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
		if err := emit(AgentEvent{Kind: "toolExecutionUpdate", ToolCallID: prepared.ToolCall.ID, ToolName: prepared.Tool.Name(), Args: prepared.Args, PartialResult: &result}); err != nil {
			select {
			case updatesErr <- err:
			default:
			}
		}
	}
	type execution struct {
		result AgentToolResult
		err    error
	}
	execCtx, cancel := context.WithCancel(ctx)
	done := make(chan execution, 1)
	go func() {
		r, e := prepared.Tool.Execute(execCtx, prepared.ToolCall.ID, prepared.Args, signal, onUpdate)
		done <- execution{r, e}
	}()
	var result AgentToolResult
	var execErr error
	select {
	case r := <-done:
		result, execErr = r.result, r.err
	case <-signal.Aborted():
		cancel()
		execErr = AbortedError{}
	case <-ctx.Done():
		cancel()
		execErr = ctx.Err()
	}
	cancel()
	accepting.Store(false)
	close(heartbeatDone)
	isError := execErr != nil
	if execErr != nil {
		result = AgentToolErrorResult(execErr.Error())
		status := "error"
		if signal.IsAborted() || IsAbortError(execErr) {
			result = AgentToolErrorResult("Tool execution aborted")
			status = "aborted"
		}
		result.Details = map[string]any{"status": status, "durationMs": uint64(time.Since(started).Milliseconds())}
	}
	select {
	case updateErr := <-updatesErr:
		result = AgentToolErrorResult(updateErr.Error())
		isError = true
	default:
	}
	return ExecutedToolCallOutcome{Result: result, IsError: isError}
}

func finalizeExecutedToolCall(ctx context.Context, current AgentContext, assistant AssistantMessage, prepared PreparedToolCall, executed ExecutedToolCallOutcome, config *AgentLoopConfig, signal AbortSignal) FinalizedToolCallOutcome {
	result, isError := executed.Result, executed.IsError
	if config.AfterToolCall != nil {
		override, err := RaceWithOptionalAbort(ctx, func(opctx context.Context) (*AfterToolCallResult, error) {
			return config.AfterToolCall(opctx, AfterToolCallContext{AssistantMessage: assistant, ToolCall: prepared.ToolCall, Args: prepared.Args, Result: result, IsError: isError, Context: cloneAgentContext(current)}, signal)
		}, &signal)
		if err != nil {
			result = AgentToolErrorResult(err.Error())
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
	return FinalizedToolCallOutcome{ToolCall: prepared.ToolCall, Result: result, IsError: isError}
}
func emitToolExecutionEnd(outcome FinalizedToolCallOutcome, emit AgentEventSink) error {
	if emit == nil {
		return nil
	}
	result := outcome.Result
	return emit(AgentEvent{Kind: "toolExecutionEnd", ToolCallID: outcome.ToolCall.ID, ToolName: outcome.ToolCall.Name, Result: &result, IsError: outcome.IsError})
}
func createToolResultMessage(outcome FinalizedToolCallOutcome) ToolResultMessage {
	return CreateToolResultMessage(outcome.ToolCall, outcome.Result, outcome.IsError)
}
func emitToolResultMessage(message ToolResultMessage, emit AgentEventSink) error {
	if emit == nil {
		return nil
	}
	row := AgentMessage{Role: "toolResult", ToolResult: &message, Timestamp: message.Timestamp}
	if err := emit(AgentEvent{Kind: "messageStart", Message: &row}); err != nil {
		return err
	}
	return emit(AgentEvent{Kind: "messageEnd", Message: &row})
}

// Compatibility adapter used by the batch dispatcher; preparation failures are ordinary tool results.
func executeOneTool(ctx context.Context, current AgentContext, assistant AssistantMessage, config *AgentLoopConfig, call ToolCall, signal AbortSignal, emit AgentEventSink) toolOutcome {
	prep := prepareToolCall(ctx, current, assistant, call, config, signal)
	var finalized FinalizedToolCallOutcome
	if prep.Prepared == nil {
		finalized = FinalizedToolCallOutcome{ToolCall: call, Result: prep.Result, IsError: prep.IsError}
	} else {
		executed := executePreparedToolCall(ctx, *prep.Prepared, config.ToolProgress, signal, emit)
		finalized = finalizeExecutedToolCall(ctx, current, assistant, *prep.Prepared, executed, config, signal)
	}
	if err := emitToolExecutionEnd(finalized, emit); err != nil {
		return toolOutcome{err: err}
	}
	return toolOutcome{complete: true, call: call, result: finalized.Result, isError: finalized.IsError, message: createToolResultMessage(finalized)}
}
func finishTool(call ToolCall, result AgentToolResult, isError bool, emit AgentEventSink, args any) toolOutcome {
	if len(result.Content) == 0 {
		result.Content = []ToolResultContent{ToolResultText("")}
	}
	outcome := FinalizedToolCallOutcome{ToolCall: call, Result: result, IsError: isError}
	if err := emitToolExecutionEnd(outcome, emit); err != nil {
		return toolOutcome{err: err}
	}
	return toolOutcome{complete: true, call: call, result: result, isError: isError, message: createToolResultMessage(outcome)}
}
func CreateToolResultMessage(call ToolCall, result AgentToolResult, isError bool) ToolResultMessage {
	content := result.Content
	if content == nil {
		content = []ToolResultContent{ToolResultText("")}
	}
	var details any = result.Details
	if details == nil {
		details = nil
	}
	return ToolResultMessage{ToolCallID: call.ID, ToolName: call.Name, Content: content, Details: details, IsError: isError, Timestamp: NowMs()}
}
