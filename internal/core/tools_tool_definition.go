package core

import "encoding/json"

type ExecutionMode string

const ExecutionModeSequential ExecutionMode = "sequential"

type ToolContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

func (b ToolContentBlock) MarshalJSON() ([]byte, error) {
	switch b.Type {
	case "text":
		return json.Marshal(struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}{b.Type, b.Text})
	case "image", "video":
		return json.Marshal(struct {
			Type     string `json:"type"`
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
		}{b.Type, b.Data, b.MimeType})
	default:
		type block ToolContentBlock
		return json.Marshal(block(b))
	}
}

func TextBlock(text string) ToolContentBlock      { return ToolContentBlock{Type: "text", Text: text} }
func (b ToolContentBlock) AsText() (string, bool) { return b.Text, b.Type == "text" }

type ToolUpdate struct {
	Content []ToolContentBlock `json:"content"`
	Details json.RawMessage    `json:"details,omitempty"`
}
type ToolExecutionResult struct {
	Content   []ToolContentBlock `json:"content"`
	Details   json.RawMessage    `json:"details,omitempty"`
	IsError   bool               `json:"isError"`
	Terminate *bool              `json:"terminate,omitempty"`
}

func TextToolResult(text string) ToolExecutionResult {
	return ToolExecutionResult{Content: []ToolContentBlock{TextBlock(text)}}
}

type ExecuteFn func(toolCallID string, params any, signal *AbortSignal, onUpdate func(ToolUpdate)) (ToolExecutionResult, error)
type PrepareArgumentsFn func(any) any

type ToolDefinition struct {
	Name             string             `json:"name"`
	Label            string             `json:"label"`
	Description      string             `json:"description"`
	PromptSnippet    string             `json:"promptSnippet"`
	Parameters       json.RawMessage    `json:"parameters"`
	ExecutionMode    *ExecutionMode     `json:"executionMode,omitempty"`
	PrepareArguments PrepareArgumentsFn `json:"-"`
	Execute          ExecuteFn          `json:"-"`
}
