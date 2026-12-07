package types

import (
	"bytes"
	"encoding/json"
	"fmt"
)

func requireAIFieldPresent(raw []byte, key string) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return err
	}
	if _, ok := object[key]; !ok {
		return fmt.Errorf("missing required field %s", key)
	}
	return nil
}

func requireAIObject(raw []byte, name string, required ...string) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return fmt.Errorf("%s must be an object", name)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return err
	}
	for _, key := range required {
		value, ok := object[key]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return fmt.Errorf("%s missing required field %s", name, key)
		}
	}
	return nil
}

func (v *ProviderResponse) UnmarshalJSON(raw []byte) error {
	if err := requireAIObject(raw, "provider response", "status", "headers"); err != nil {
		return err
	}
	type alias ProviderResponse
	var value alias
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*v = ProviderResponse(value)
	return nil
}
func (v ProviderResponse) MarshalJSON() ([]byte, error) {
	headers := v.Headers
	if headers == nil {
		headers = map[string]string{}
	}
	return encodeOrdered([]struct {
		k string
		v any
	}{{"status", v.Status}, {"headers", headers}}, NewOrderedObject())
}

func (v *ThinkingBudgets) UnmarshalJSON(raw []byte) error {
	if err := requireAIObject(raw, "thinking budgets"); err != nil {
		return err
	}
	type alias ThinkingBudgets
	var value alias
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*v = ThinkingBudgets(value)
	return nil
}
func (v *TextSignatureV1) UnmarshalJSON(raw []byte) error {
	if err := requireAIObject(raw, "text signature", "v", "id"); err != nil {
		return err
	}
	type alias TextSignatureV1
	var value alias
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*v = TextSignatureV1(value)
	return nil
}
func (v *UsageCost) UnmarshalJSON(raw []byte) error {
	if err := requireAIObject(raw, "usage cost", "input", "output", "cacheRead", "cacheWrite", "total"); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	var value UsageCost
	for key, target := range map[string]*JsNumber{
		"input": &value.Input, "output": &value.Output, "cacheRead": &value.CacheRead,
		"cacheWrite": &value.CacheWrite, "total": &value.Total,
	} {
		if err := json.Unmarshal(fields[key], target); err != nil {
			return err
		}
	}
	*v = value
	return nil
}
func (v *Usage) UnmarshalJSON(raw []byte) error {
	if err := requireAIObject(raw, "usage", "input", "output", "cacheRead", "cacheWrite", "totalTokens", "cost"); err != nil {
		return err
	}
	type alias Usage
	var value alias
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*v = Usage(value)
	return nil
}
func (v *RemoteCompactionReplay) UnmarshalJSON(raw []byte) error {
	if err := requireAIObject(raw, "remote compaction replay", "remote"); err != nil {
		return err
	}
	type alias RemoteCompactionReplay
	var value alias
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*v = RemoteCompactionReplay(value)
	return nil
}
func (v *AssistantMessageDiagnostic) UnmarshalJSON(raw []byte) error {
	if err := requireAIObject(raw, "assistant diagnostic", "type", "timestamp"); err != nil {
		return err
	}
	var value struct {
		Type      string          `json:"type"`
		Timestamp uint64          `json:"timestamp"`
		Error     json.RawMessage `json:"error"`
		Details   *OrderedObject  `json:"details"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	var diagnosticError *DiagnosticErrorInfo
	if len(value.Error) != 0 {
		// Older lifecycle failures stored the error message as a JSON string.
		if value.Type == "agent_lifecycle_failure" && value.Error[0] == '"' {
			diagnosticError = &DiagnosticErrorInfo{}
			if err := json.Unmarshal(value.Error, &diagnosticError.Message); err != nil {
				return err
			}
		} else if err := json.Unmarshal(value.Error, &diagnosticError); err != nil {
			return err
		}
	}
	v.Type, v.Timestamp, v.Error = value.Type, value.Timestamp, diagnosticError
	v.Details = NewOrderedObject()
	v.DetailsPresent = value.Details != nil
	if value.Details != nil {
		v.Details = *value.Details
	}
	return nil
}
func (v AssistantMessageDiagnostic) MarshalJSON() ([]byte, error) {
	fields := []struct {
		k string
		v any
	}{{"type", v.Type}, {"timestamp", v.Timestamp}, {"error", v.Error}}
	if v.DetailsPresent || len(v.Details.Keys) > 0 || len(v.Details.Values) > 0 {
		fields = append(fields, struct {
			k string
			v any
		}{"details", v.Details})
	}
	return encodeOrdered(fields, NewOrderedObject())
}
func (v *DiagnosticErrorInfo) UnmarshalJSON(raw []byte) error {
	*v = DiagnosticErrorInfo{}
	if err := requireAIObject(raw, "diagnostic error", "message"); err != nil {
		return err
	}
	return decodeFlat(raw, map[string]any{"name": &v.Name, "message": &v.Message, "stack": &v.Stack, "code": &v.Code}, &v.Rest)
}
func (v DiagnosticErrorInfo) MarshalJSON() ([]byte, error) {
	return encodeOrdered([]struct {
		k string
		v any
	}{{"name", v.Name}, {"message", v.Message}, {"stack", v.Stack}, {"code", v.Code}}, v.Rest)
}
func (v *ModelCost) UnmarshalJSON(raw []byte) error {
	if err := requireAIObject(raw, "model cost", "input", "output", "cacheRead", "cacheWrite"); err != nil {
		return err
	}
	type alias ModelCost
	var value alias
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*v = ModelCost(value)
	return nil
}
func (v *Tool) UnmarshalJSON(raw []byte) error {
	if err := requireAIObject(raw, "tool", "name", "description"); err != nil {
		return err
	}
	if err := requireAIFieldPresent(raw, "parameters"); err != nil {
		return err
	}
	type alias Tool
	var value alias
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*v = Tool(value)
	return nil
}
func (v *Context) UnmarshalJSON(raw []byte) error {
	if err := requireAIObject(raw, "context", "messages"); err != nil {
		return err
	}
	type alias Context
	var value alias
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*v = Context(value)
	return nil
}
func (v *Model) UnmarshalJSON(raw []byte) error {
	if err := requireAIObject(raw, "model", "id", "name", "api", "provider", "baseUrl", "reasoning", "input", "cost", "contextWindow", "maxTokens"); err != nil {
		return err
	}
	type alias Model
	var value alias
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*v = Model(value)
	return nil
}

func (v *UserMessage) UnmarshalJSON(raw []byte) error {
	*v = UserMessage{}
	if err := requireAIObject(raw, "user message", "content", "timestamp"); err != nil {
		return err
	}
	return decodeFlat(raw, map[string]any{"content": &v.Content, "timestamp": &v.Timestamp}, &v.Rest)
}
func (v UserMessage) MarshalJSON() ([]byte, error) {
	return encodeOrdered([]struct {
		k string
		v any
	}{{"content", v.Content}, {"timestamp", v.Timestamp}}, v.Rest)
}
func (v *AssistantMessage) UnmarshalJSON(raw []byte) error {
	*v = AssistantMessage{}
	if err := requireAIObject(raw, "assistant message", "content", "api", "provider", "model", "usage", "stopReason", "timestamp"); err != nil {
		return err
	}
	return decodeFlat(raw, map[string]any{"content": &v.Content, "api": &v.Api, "provider": &v.Provider, "model": &v.Model, "responseModel": &v.ResponseModel, "responseId": &v.ResponseID, "diagnostics": &v.Diagnostics, "usage": &v.Usage, "stopReason": &v.StopReason, "stopReasonRaw": &v.StopReasonRaw, "errorMessage": &v.ErrorMessage, "timestamp": &v.Timestamp}, &v.Rest)
}
func (v AssistantMessage) MarshalJSON() ([]byte, error) {
	content := v.Content
	if content == nil {
		content = []AssistantContentBlock{}
	}
	fields := []struct {
		k string
		v any
	}{{"content", content}, {"api", v.Api}, {"provider", v.Provider}, {"model", v.Model}, {"responseModel", v.ResponseModel}, {"responseId", v.ResponseID}}
	if v.Diagnostics != nil {
		fields = append(fields, struct {
			k string
			v any
		}{"diagnostics", v.Diagnostics})
	}
	fields = append(fields, struct {
		k string
		v any
	}{"usage", v.Usage}, struct {
		k string
		v any
	}{"stopReason", v.StopReason}, struct {
		k string
		v any
	}{"stopReasonRaw", v.StopReasonRaw}, struct {
		k string
		v any
	}{"errorMessage", v.ErrorMessage}, struct {
		k string
		v any
	}{"timestamp", v.Timestamp})
	return encodeOrdered(fields, v.Rest)
}
func (v *ToolResultMessage) UnmarshalJSON(raw []byte) error {
	*v = ToolResultMessage{}
	if err := requireAIObject(raw, "tool result", "toolCallId", "content", "isError", "timestamp"); err != nil {
		return err
	}
	if err := decodeFlat(raw, map[string]any{"toolCallId": &v.ToolCallID, "toolName": &v.ToolName, "content": &v.Content, "details": &v.Details, "isError": &v.IsError, "timestamp": &v.Timestamp}, &v.Rest); err != nil {
		return err
	}
	if bytes.Equal(bytes.TrimSpace(v.Details), []byte("null")) {
		v.Details = nil
	}
	return nil
}
func (v ToolResultMessage) MarshalJSON() ([]byte, error) {
	content := v.Content
	if content == nil {
		content = []UserContentBlock{}
	}
	fields := []struct {
		k string
		v any
	}{{"toolCallId", v.ToolCallID}}
	if v.ToolName != "" {
		fields = append(fields, struct {
			k string
			v any
		}{"toolName", v.ToolName})
	}
	fields = append(fields, struct {
		k string
		v any
	}{"content", content})
	if len(v.Details) > 0 {
		fields = append(fields, struct {
			k string
			v any
		}{"details", v.Details})
	}
	fields = append(fields, struct {
		k string
		v any
	}{"isError", v.IsError}, struct {
		k string
		v any
	}{"timestamp", v.Timestamp})
	return encodeOrdered(fields, v.Rest)
}

func (v Context) MarshalJSON() ([]byte, error) {
	messages := v.Messages
	if messages == nil {
		messages = []Message{}
	}
	fields := []struct {
		k string
		v any
	}{{"systemPrompt", v.SystemPrompt}, {"messages", messages}}
	if v.Tools != nil {
		fields = append(fields, struct {
			k string
			v any
		}{"tools", v.Tools})
	}
	return encodeOrdered(fields, NewOrderedObject())
}
func (v Model) MarshalJSON() ([]byte, error) {
	input := v.Input
	if input == nil {
		input = []ModelInput{}
	}
	fields := []struct {
		k string
		v any
	}{{"id", v.ID}, {"name", v.Name}, {"api", v.Api}, {"provider", v.Provider}, {"baseUrl", v.BaseURL}, {"reasoning", v.Reasoning}}
	if v.ThinkingLevelMap != nil {
		fields = append(fields, struct {
			k string
			v any
		}{"thinkingLevelMap", v.ThinkingLevelMap})
	}
	fields = append(fields, struct {
		k string
		v any
	}{"input", input}, struct {
		k string
		v any
	}{"cost", v.Cost}, struct {
		k string
		v any
	}{"contextWindow", v.ContextWindow}, struct {
		k string
		v any
	}{"maxTokens", v.MaxTokens})
	if v.MaxTokensExplicit {
		fields = append(fields, struct {
			k string
			v any
		}{"maxTokensExplicit", true})
	}
	if v.Featured != nil {
		fields = append(fields, struct {
			k string
			v any
		}{"featured", v.Featured})
	}
	if v.Headers != nil {
		fields = append(fields, struct {
			k string
			v any
		}{"headers", v.Headers})
	}
	if v.Compat != nil {
		fields = append(fields, struct {
			k string
			v any
		}{"compat", v.Compat})
	}
	return encodeOrdered(fields, NewOrderedObject())
}

func (v *RemoteCompaction) UnmarshalJSON(raw []byte) error {
	if err := requireAIObject(raw, "remote compaction", "provider", "model"); err != nil {
		return err
	}
	if err := requireAIFieldPresent(raw, "payload"); err != nil {
		return err
	}
	type alias RemoteCompaction
	var value alias
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*v = RemoteCompaction(value)
	return nil
}
