package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
)

type AcpInitializeResult struct {
	ProtocolVersion   uint64               `json:"protocolVersion"`
	AgentCapabilities AcpAgentCapabilities `json:"agentCapabilities"`
	AgentInfo         AcpAgentInfo         `json:"agentInfo"`
	Meta              any                  `json:"_meta"`
}
type AcpAgentCapabilities struct {
	LoadSession         bool                   `json:"loadSession"`
	PromptCapabilities  AcpPromptCapabilities  `json:"promptCapabilities"`
	McpCapabilities     *AcpMcpCapabilities    `json:"mcpCapabilities,omitempty"`
	SessionCapabilities AcpSessionCapabilities `json:"sessionCapabilities"`
}
type AcpPromptCapabilities struct {
	Image           bool `json:"image"`
	EmbeddedContext bool `json:"embeddedContext"`
}
type AcpMcpCapabilities struct {
	HTTP bool `json:"http"`
}
type AcpSessionCapabilities struct {
	Close map[string]any `json:"close"`
	List  map[string]any `json:"list"`
}
type AcpAgentInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Version string `json:"version"`
}
type AcpToolKind string

const (
	AcpToolRead    AcpToolKind = "read"
	AcpToolEdit    AcpToolKind = "edit"
	AcpToolDelete  AcpToolKind = "delete"
	AcpToolMove    AcpToolKind = "move"
	AcpToolSearch  AcpToolKind = "search"
	AcpToolExecute AcpToolKind = "execute"
	AcpToolThink   AcpToolKind = "think"
	AcpToolFetch   AcpToolKind = "fetch"
	AcpToolOther   AcpToolKind = "other"
)

func AcpToolKindOf(tool string) AcpToolKind {
	if tool == "bash" || tool == "python_repl" || tool == "python" || tool == "ipython" {
		return AcpToolExecute
	}
	switch tool {
	case "read":
		return AcpToolRead
	case "edit", "write":
		return AcpToolEdit
	default:
		return AcpToolOther
	}
}

type AcpToolStatus string

const (
	AcpToolPending    AcpToolStatus = "pending"
	AcpToolInProgress AcpToolStatus = "in_progress"
	AcpToolCompleted  AcpToolStatus = "completed"
	AcpToolFailed     AcpToolStatus = "failed"
)

type AcpStopReason string

const (
	AcpStopEndTurn         AcpStopReason = "end_turn"
	AcpStopMaxTokens       AcpStopReason = "max_tokens"
	AcpStopMaxTurnRequests AcpStopReason = "max_turn_requests"
	AcpStopRefusal         AcpStopReason = "refusal"
	AcpStopCancelled       AcpStopReason = "cancelled"
)

type AcpStopReasonResponse struct {
	StopReason AcpStopReason `json:"stopReason"`
}
type AcpTextBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func NewAcpTextBlock(text string) AcpTextBlock { return AcpTextBlock{Type: "text", Text: text} }

type AcpToolCallContent struct {
	Type    string       `json:"type"`
	Content AcpTextBlock `json:"content"`
}

func NewAcpToolCallContent(text string) AcpToolCallContent {
	return AcpToolCallContent{Type: "content", Content: NewAcpTextBlock(text)}
}

type AcpImageBlock struct {
	Data     string
	MimeType string
}
type AcpAdmittedPrompt struct {
	Text   string
	Images []AcpImageBlock
}
type AcpPromptBlockError struct{}

func (e AcpPromptBlockError) Error() string {
	return "image block requires base64 `data` and `mimeType` strings"
}
func AcpParsePromptBlocks(prompt []any) (string, []AcpImageBlock, error) {
	var texts []string
	var images []AcpImageBlock
	for _, raw := range prompt {
		o, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		switch o["type"] {
		case "text":
			if t, ok := o["text"].(string); ok {
				texts = append(texts, t)
			}
		case "image":
			data, a := o["data"].(string)
			mime, b := o["mimeType"].(string)
			if !a || !b {
				return "", nil, AcpPromptBlockError{}
			}
			images = append(images, AcpImageBlock{data, mime})
		case "resource":
			r, _ := o["resource"].(map[string]any)
			text, hasText := r["text"].(string)
			if hasText {
				uri, hasURI := r["uri"].(string)
				if hasURI {
					uri += "\n"
				}
				texts = append(texts, uri+text)
			}
		case "resource_link":
			if uri, ok := o["uri"].(string); ok {
				texts = append(texts, uri)
			}
		}
	}
	return strings.Join(texts, "\n"), images, nil
}

type AcpNewSessionParams struct {
	Cwd        *string
	McpServers []any
}
type AcpPromptParams struct {
	SessionID string
	Prompt    []any
}
type AcpSetConfigOptionParams struct {
	SessionID, ConfigID string
	Value               any
}

func AcpInitializeResultForVersion(version string) AcpInitializeResult {
	return AcpInitializeResult{1, AcpAgentCapabilities{true, AcpPromptCapabilities{true, true}, &AcpMcpCapabilities{true}, AcpSessionCapabilities{map[string]any{}, map[string]any{}}}, AcpAgentInfo{"beehive", "Beehive", version}, map[string]any{"ai.beehive": map[string]any{}}}
}

// AcpSessionUpdate represents a tagged ACP session/update object.
type AcpSessionUpdate map[string]any

func AcpUpdate(tag string, fields map[string]any) AcpSessionUpdate {
	out := AcpSessionUpdate{"sessionUpdate": tag}
	for k, v := range fields {
		out[k] = v
	}
	return out
}
func (u AcpSessionUpdate) ToBareValue() map[string]any { return map[string]any(u) }
func AcpMarshalUpdate(u AcpSessionUpdate) ([]byte, error) {
	b, e := json.Marshal(u)
	if e != nil {
		return nil, fmt.Errorf("marshal ACP update: %w", e)
	}
	return b, nil
}
func AcpParseNewSessionParams(v map[string]any) AcpNewSessionParams {
	p := AcpNewSessionParams{}
	if cwd, ok := v["cwd"].(string); ok {
		p.Cwd = &cwd
	}
	p.McpServers, _ = v["mcpServers"].([]any)
	return p
}
func AcpParsePromptParams(v map[string]any) AcpPromptParams {
	p := AcpPromptParams{}
	p.SessionID, _ = v["sessionId"].(string)
	p.Prompt, _ = v["prompt"].([]any)
	return p
}
func AcpParseSetConfigOptionParams(v map[string]any) AcpSetConfigOptionParams {
	p := AcpSetConfigOptionParams{}
	p.SessionID, _ = v["sessionId"].(string)
	p.ConfigID, _ = v["configId"].(string)
	p.Value = v["value"]
	return p
}
func AcpUserMessageChunk(content AcpTextBlock) AcpSessionUpdate {
	return AcpUpdate("user_message_chunk", map[string]any{"content": content})
}
func AcpAgentMessageChunk(id string, content AcpTextBlock) AcpSessionUpdate {
	return AcpUpdate("agent_message_chunk", map[string]any{"messageId": id, "content": content})
}
func AcpAgentThoughtChunk(id string, content AcpTextBlock) AcpSessionUpdate {
	return AcpUpdate("agent_thought_chunk", map[string]any{"messageId": id, "content": content})
}
func AcpToolCall(id, title string, kind AcpToolKind, status AcpToolStatus, input any) AcpSessionUpdate {
	return AcpUpdate("tool_call", map[string]any{"toolCallId": id, "title": title, "kind": kind, "status": status, "rawInput": input})
}
func AcpSessionInfoUpdate(meta any) AcpSessionUpdate {
	return AcpUpdate("session_info_update", map[string]any{"_meta": meta})
}
func AcpConfigOptionUpdate(options []SessionConfigOption) AcpSessionUpdate {
	return AcpUpdate("config_option_update", map[string]any{"configOptions": options})
}
func AcpToolCallUpdate(id string, status *AcpToolStatus, content []AcpToolCallContent, meta any) AcpSessionUpdate {
	f := map[string]any{"toolCallId": id}
	if status != nil {
		f["status"] = *status
	}
	if content != nil {
		f["content"] = content
	}
	if meta != nil {
		f["_meta"] = meta
	}
	return AcpUpdate("tool_call_update", f)
}
