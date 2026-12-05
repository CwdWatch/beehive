package agent

import (
	"context"
	"encoding/json"
	"sync"
)

type ExecutedToolCallBatch struct {
	Messages  []ToolResultMessage
	Terminate bool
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
func AgentToolErrorResult(message string) AgentToolResult {
	return AgentToolResult{Content: []ToolResultContent{ToolResultText(message)}, Details: map[string]any{}}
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
	if sequential {
		return executeToolCallsSequential(ctx, current, assistant, config, calls, signal, emit)
	}
	return executeToolCallsParallel(ctx, current, assistant, config, calls, signal, emit)
}
func executeToolCallsSequential(ctx context.Context, current AgentContext, assistant AssistantMessage, config *AgentLoopConfig, calls []ToolCall, signal AbortSignal, emit AgentEventSink) (ExecutedToolCallBatch, error) {
	batch := ExecutedToolCallBatch{Messages: []ToolResultMessage{}}
	finalized := make([]FinalizedToolCallOutcome, 0, len(calls))
	for _, call := range calls {
		if signal.IsAborted() {
			break
		}
		var args any = map[string]any{}
		if len(call.Arguments) > 0 {
			if err := json.Unmarshal(call.Arguments, &args); err != nil {
				args = string(call.Arguments)
			}
		}
		if emit != nil {
			if err := emit(AgentEvent{Kind: "toolExecutionStart", ToolCallID: call.ID, ToolName: call.Name, Args: args}); err != nil {
				return batch, err
			}
		}
		prep := prepareToolCall(ctx, current, assistant, call, config, signal)
		var outcome FinalizedToolCallOutcome
		if prep.Prepared == nil {
			outcome = FinalizedToolCallOutcome{ToolCall: call, Result: prep.Result, IsError: prep.IsError}
		} else {
			executed := executePreparedToolCall(ctx, *prep.Prepared, config.ToolProgress, signal, emit)
			outcome = finalizeExecutedToolCall(ctx, current, assistant, *prep.Prepared, executed, config, signal)
		}
		if err := emitToolExecutionEnd(outcome, emit); err != nil {
			return batch, err
		}
		message := createToolResultMessage(outcome)
		landToolResult(&message, current, batch.Messages, config)
		if err := emitToolResultMessage(message, emit); err != nil {
			return batch, err
		}
		batch.Messages = append(batch.Messages, message)
		finalized = append(finalized, outcome)
		if signal.IsAborted() {
			break
		}
	}
	batch.Terminate = shouldTerminateToolBatch(finalized)
	return batch, nil
}
func executeToolCallsParallel(ctx context.Context, current AgentContext, assistant AssistantMessage, config *AgentLoopConfig, calls []ToolCall, signal AbortSignal, emit AgentEventSink) (ExecutedToolCallBatch, error) {
	type taskResult struct {
		outcome FinalizedToolCallOutcome
		err     error
	}
	entries := make([]taskResult, len(calls))
	tasks := make([]<-chan taskResult, len(calls))
	var wg sync.WaitGroup
	for i, call := range calls {
		var args any = map[string]any{}
		if len(call.Arguments) > 0 {
			if err := json.Unmarshal(call.Arguments, &args); err != nil {
				args = string(call.Arguments)
			}
		}
		if emit != nil {
			if err := emit(AgentEvent{Kind: "toolExecutionStart", ToolCallID: call.ID, ToolName: call.Name, Args: args}); err != nil {
				return ExecutedToolCallBatch{}, err
			}
		}
		prep := prepareToolCall(ctx, current, assistant, call, config, signal)
		if prep.Prepared == nil {
			outcome := FinalizedToolCallOutcome{ToolCall: call, Result: prep.Result, IsError: prep.IsError}
			if err := emitToolExecutionEnd(outcome, emit); err != nil {
				return ExecutedToolCallBatch{}, err
			}
			entries[i] = taskResult{outcome: outcome}
			continue
		}
		channel := make(chan taskResult, 1)
		tasks[i] = channel
		prepared := *prep.Prepared
		currentCopy := cloneAgentContext(current)
		assistantCopy := assistant
		configCopy := *config
		wg.Add(1)
		go func() {
			defer wg.Done()
			executed := executePreparedToolCall(ctx, prepared, configCopy.ToolProgress, signal, emit)
			outcome := finalizeExecutedToolCall(ctx, currentCopy, assistantCopy, prepared, executed, &configCopy, signal)
			err := emitToolExecutionEnd(outcome, emit)
			channel <- taskResult{outcome: outcome, err: err}
		}()
	}
	wg.Wait()
	for i, task := range tasks {
		if task != nil {
			entries[i] = <-task
		}
	}
	batch := ExecutedToolCallBatch{Messages: []ToolResultMessage{}}
	finalized := make([]FinalizedToolCallOutcome, 0, len(entries))
	for _, entry := range entries {
		if entry.err != nil {
			return batch, entry.err
		}
		finalized = append(finalized, entry.outcome)
		message := createToolResultMessage(entry.outcome)
		landToolResult(&message, current, batch.Messages, config)
		if err := emitToolResultMessage(message, emit); err != nil {
			return batch, err
		}
		batch.Messages = append(batch.Messages, message)
	}
	batch.Terminate = shouldTerminateToolBatch(finalized)
	return batch, nil
}
func landToolResult(message *ToolResultMessage, current AgentContext, batchPrefix []ToolResultMessage, config *AgentLoopConfig) {
	if config.ToolResultLanding != nil {
		config.ToolResultLanding(message, current.Messages, batchPrefix, config.Model)
	}
}
func shouldTerminateToolBatch(finalized []FinalizedToolCallOutcome) bool {
	for _, outcome := range finalized {
		if outcome.Result.Terminate != nil && *outcome.Result.Terminate {
			return true
		}
	}
	return false
}
