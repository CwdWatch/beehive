package agent

import (
	"context"
	"encoding/json"
	"fmt"
)

type ExecutedToolCallBatch struct {
	Messages  []ToolResultMessage
	Terminate bool
}

func FindTool(tools []AgentTool, name string) AgentTool {
	for _, t := range tools {
		if t.Name() == name {
			return t
		}
	}
	return nil
}
func ExecuteToolCalls(ctx context.Context, tools []AgentTool, calls []ToolCall, signal AbortSignal) (ExecutedToolCallBatch, error) {
	out := ExecutedToolCallBatch{Messages: []ToolResultMessage{}}
	for _, call := range calls {
		if signal.IsAborted() {
			break
		}
		tool := FindTool(tools, call.Name)
		result := AgentToolResult{}
		isErr := false
		if tool == nil {
			result = ToolResult(fmt.Sprintf("Tool not found: %s", call.Name))
			isErr = true
		} else {
			var params any
			if err := json.Unmarshal(call.Arguments, &params); err != nil {
				return out, err
			}
			var err error
			result, err = tool.Execute(ctx, call.ID, params, signal)
			if err != nil {
				result = ToolResult(err.Error())
				isErr = true
			}
		}
		content := result.Content
		if len(content) == 0 {
			content = []ToolResultContent{ToolResultText("")}
		}
		msg := ToolResultMessage{ToolCallID: call.ID, ToolName: call.Name, Content: content, Details: result.Details, IsError: isErr, Timestamp: NowMs()}
		out.Messages = append(out.Messages, msg)
		if result.Terminate != nil && *result.Terminate {
			out.Terminate = true
		}
	}
	return out, nil
}
