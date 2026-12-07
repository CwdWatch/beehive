package ai

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/types"
	"strings"
)

const nonVisionUserImagePlaceholder = "(image omitted: model does not support images)"
const nonVisionToolImagePlaceholder = "(tool image omitted: model does not support images)"
const nonVideoUserVideoPlaceholder = "(video omitted: model does not support video)"
const nonVideoToolVideoPlaceholder = "(tool video omitted: model does not support video)"

type ToolCallIDNormalizer func(string, *types.Model, *types.AssistantMessage) *string

func TransformMessagesWithNormalizer(messages []types.Message, model *types.Model, normalize ToolCallIDNormalizer) []types.Message {
	return transformMessagesWithNormalizer(messages, model, normalize)
}
func transformMessagesWithNormalizer(messages []types.Message, model *types.Model, normalize ToolCallIDNormalizer) []types.Message {
	if model == nil {
		return append([]types.Message(nil), messages...)
	}
	aware := append([]types.Message(nil), messages...)
	if !SupportsImageInput(model) || !SupportsVideoInput(model) {
		for i := range aware {
			if aware[i].User != nil {
				user := *aware[i].User
				aware[i].User = &user
			} else if aware[i].ToolResult != nil {
				result := *aware[i].ToolResult
				aware[i].ToolResult = &result
			}
		}
	}
	if !SupportsImageInput(model) {
		for i := range aware {
			if u := aware[i].User; u != nil {
				if u.Content.Blocks != nil {
					u.Content.Blocks = replaceUserImages(u.Content.Blocks, nonVisionUserImagePlaceholder)
				}
			} else if tr := aware[i].ToolResult; tr != nil {
				tr.Content = replaceToolImages(tr.Content, nonVisionToolImagePlaceholder)
			}
		}
	}
	if !SupportsVideoInput(model) {
		for i := range aware {
			if u := aware[i].User; u != nil {
				if u.Content.Blocks != nil {
					u.Content.Blocks = replaceUserVideos(u.Content.Blocks, nonVideoUserVideoPlaceholder)
				}
			} else if tr := aware[i].ToolResult; tr != nil {
				tr.Content = replaceToolVideos(tr.Content, nonVideoToolVideoPlaceholder)
			}
		}
	}
	idMap := map[string]string{}
	transformed := make([]*types.Message, 0, len(aware))
	for _, msg := range aware {
		if msg.User != nil {
			copy := msg
			transformed = append(transformed, &copy)
			continue
		}
		if msg.ToolResult != nil {
			copy := msg
			result := *msg.ToolResult
			if id, ok := idMap[result.ToolCallID]; ok {
				result.ToolCallID = id
			}
			copy.ToolResult = &result
			transformed = append(transformed, &copy)
			continue
		}
		if msg.Assistant == nil {
			copy := msg
			transformed = append(transformed, &copy)
			continue
		}
		a := *msg.Assistant
		same := a.Provider == model.Provider && a.Api == model.Api && a.Model == model.ID
		content := make([]types.AssistantContentBlock, 0, len(a.Content))
		for _, block := range a.Content {
			switch block.Type {
			case "thinking":
				if block.Thinking == nil {
					content = append(content, block)
					continue
				}
				th := block.Thinking
				if th.Redacted != nil && *th.Redacted {
					if same {
						content = append(content, block)
					}
					continue
				}
				if same && th.ThinkingSignature != nil {
					content = append(content, block)
					continue
				}
				if strings.TrimSpace(th.Thinking) == "" {
					continue
				}
				if same {
					content = append(content, block)
				} else {
					text := types.TextContent{Text: th.Thinking}
					content = append(content, types.AssistantContentBlock{Type: "text", Text: &text})
				}
			case "toolCall":
				if block.ToolCall == nil {
					content = append(content, block)
					continue
				}
				call := *block.ToolCall
				if strings.TrimSpace(call.Name) == "" {
					continue
				}
				if !same && call.ThoughtSignature != nil {
					call.ThoughtSignature = nil
				}
				if !same && normalize != nil {
					if id := normalize(call.ID, model, &a); id != nil && *id != call.ID {
						idMap[call.ID] = *id
						call.ID = *id
					}
				}
				content = append(content, types.AssistantContentBlock{Type: "toolCall", ToolCall: &call})
			default:
				content = append(content, block)
			}
		}
		unnamed := false
		for _, b := range a.Content {
			if b.Type == "toolCall" && b.ToolCall != nil && strings.TrimSpace(b.ToolCall.Name) == "" {
				unnamed = true
			}
		}
		if len(content) == 0 && unnamed {
			transformed = append(transformed, nil)
			continue
		}
		a.Content = content
		copy := types.Message{Role: msg.Role, Assistant: &a, Raw: msg.Raw}
		transformed = append(transformed, &copy)
	}
	result := make([]types.Message, 0, len(transformed))
	pending := []types.ToolCall{}
	existing := map[string]bool{}
	appendMissing := func() {
		for _, call := range pending {
			if !existing[call.ID] {
				result = append(result, types.Message{Role: "toolResult", ToolResult: &types.ToolResultMessage{ToolCallID: call.ID, ToolName: call.Name, Content: []types.UserContentBlock{{Type: "text", Text: "No result provided"}}, IsError: true, Timestamp: DiagnosticsNowMS()}})
			}
		}
		pending = nil
		existing = map[string]bool{}
	}
	for _, ptr := range transformed {
		if ptr == nil {
			appendMissing()
			continue
		}
		msg := *ptr
		if msg.Assistant != nil {
			appendMissing()
			a := *msg.Assistant
			if a.StopReason == types.StopReasonError || a.StopReason == types.StopReasonAborted {
				continue
			}
			calls := []types.ToolCall{}
			for _, b := range a.Content {
				if b.Type == "toolCall" && b.ToolCall != nil {
					calls = append(calls, *b.ToolCall)
				}
			}
			if len(calls) > 0 {
				pending = calls
				existing = map[string]bool{}
			}
			result = append(result, msg)
		} else if msg.ToolResult != nil {
			if !pendingContains(pending, msg.ToolResult.ToolCallID) {
				continue
			}
			existing[msg.ToolResult.ToolCallID] = true
			result = append(result, msg)
		} else if msg.User != nil {
			appendMissing()
			result = append(result, msg)
		} else {
			result = append(result, msg)
		}
	}
	appendMissing()
	return result
}
func replaceUserImages(blocks []types.UserContentBlock, p string) []types.UserContentBlock {
	return replaceUserMedia(blocks, "image", p)
}
func replaceUserVideos(blocks []types.UserContentBlock, p string) []types.UserContentBlock {
	return replaceUserMedia(blocks, "video", p)
}
func replaceToolImages(blocks []types.UserContentBlock, p string) []types.UserContentBlock {
	return replaceUserMedia(blocks, "image", p)
}
func replaceToolVideos(blocks []types.UserContentBlock, p string) []types.UserContentBlock {
	return replaceUserMedia(blocks, "video", p)
}
func replaceUserMedia(blocks []types.UserContentBlock, kind, placeholder string) []types.UserContentBlock {
	out := make([]types.UserContentBlock, 0, len(blocks))
	prev := false
	for _, b := range blocks {
		if b.Type == kind {
			if !prev {
				out = append(out, types.UserContentBlock{Type: "text", Text: placeholder})
			}
			prev = true
			continue
		}
		prev = b.Type == "text" && b.Text == placeholder
		out = append(out, b)
	}
	return out
}
func pendingContains(calls []types.ToolCall, id string) bool {
	for _, c := range calls {
		if c.ID == id {
			return true
		}
	}
	return false
}
func isUnnamedToolCall(c *types.ToolCall) bool { return c == nil || strings.TrimSpace(c.Name) == "" }
func TransformMessages(messages []types.Message, model *types.Model) []types.Message {
	return transformMessagesWithNormalizer(messages, model, nil)
}
func rawValue(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
