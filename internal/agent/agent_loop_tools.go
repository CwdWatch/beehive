package agent

import (
	"context"
	"sync"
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

func AgentToolErrorResult(message string) AgentToolResult {
	return AgentToolResult{Content: []ToolResultContent{ToolResultText(message)}, Details: map[string]any{}}
}
