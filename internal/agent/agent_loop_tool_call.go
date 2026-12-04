package agent

import (
	"encoding/json"
)

func CreateToolResultMessage(call ToolCall, result AgentToolResult, isError bool) ToolResultMessage {
	content := result.Content
	if content == nil {
		content = []ToolResultContent{ToolResultText("")}
	}
	return ToolResultMessage{ToolCallID: call.ID, ToolName: call.Name, Content: content, Details: result.Details, IsError: isError, Timestamp: NowMs()}
}
func jsonUnmarshal(raw json.RawMessage, v any) error { return json.Unmarshal(raw, v) }
