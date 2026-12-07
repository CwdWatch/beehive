package ai

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

type GoogleStreamState struct {
	currentKind     string
	toolCallCounter uint64
}

func NewGoogleStreamState() *GoogleStreamState { return &GoogleStreamState{} }
func googleStreamEvent(writer *AssistantMessageEventWriter, kind string, fields map[string]any) {
	fields["type"] = kind
	raw, err := json.Marshal(fields)
	if err == nil {
		writer.Push(types.AssistantMessageEvent{Type: kind, Raw: raw})
	}
}
func googleObject(value any) map[string]any { object, _ := value.(map[string]any); return object }
func googleString(value any, key string) (string, bool) {
	object := googleObject(value)
	if object == nil {
		return "", false
	}
	text, ok := object[key].(string)
	return text, ok
}
func googleUint(value any, key string) uint64 {
	object := googleObject(value)
	if object == nil {
		return 0
	}
	switch n := object[key].(type) {
	case float64:
		if n > 0 {
			return uint64(n)
		}
	case json.Number:
		v, err := strconv.ParseUint(string(n), 10, 64)
		if err == nil {
			return v
		}
	case int:
		if n > 0 {
			return uint64(n)
		}
	case int64:
		if n > 0 {
			return uint64(n)
		}
	case uint:
		return uint64(n)
	case uint32:
		return uint64(n)
	case uint64:
		return n
	}
	return 0
}
func googleContent(kind string, text *types.TextContent, thinking *types.ThinkingContent, call *types.ToolCall) types.AssistantContentBlock {
	return types.AssistantContentBlock{Type: kind, Text: text, Thinking: thinking, ToolCall: call}
}
func (state *GoogleStreamState) closeCurrentBlock(output *AssistantMessage, writer *AssistantMessageEventWriter) {
	if state.currentKind == "" || len(output.Content) == 0 {
		state.currentKind = ""
		return
	}
	index := len(output.Content) - 1
	switch state.currentKind {
	case "text":
		block := output.Content[index].Text
		text := ""
		if block != nil {
			text = block.Text
		}
		googleStreamEvent(writer, "text_end", map[string]any{"contentIndex": index, "content": text, "partial": output})
	default:
		block := output.Content[index].Thinking
		text := ""
		if block != nil {
			text = block.Thinking
		}
		googleStreamEvent(writer, "thinking_end", map[string]any{"contentIndex": index, "content": text, "partial": output})
	}
	state.currentKind = ""
}
func (state *GoogleStreamState) HandleChunk(chunk any, model *Model, output *AssistantMessage, writer *AssistantMessageEventWriter) error {
	if output.ResponseID == nil {
		if id, ok := googleString(chunk, "responseId"); ok {
			output.ResponseID = &id
		}
	}
	var candidate any
	if candidates, ok := googleObject(chunk)["candidates"].([]any); ok && len(candidates) > 0 {
		candidate = candidates[0]
	}
	if candidate != nil {
		if content := googleObject(candidate)["content"]; content != nil {
			if parts, ok := googleObject(content)["parts"].([]any); ok {
				for _, part := range parts {
					partObject := googleObject(part)
					text, textPresent := googleString(part, "text")
					if textPresent {
						partJSON, _ := json.Marshal(part)
						isThinking := IsGoogleThinkingPart(partJSON)
						signature, hasSignature := googleString(part, "thoughtSignature")
						if !hasSignature || signature == "" {
							hasSignature = false
						}
						canMerge := !hasSignature && len(output.Content) > 0
						if canMerge {
							last := output.Content[len(output.Content)-1]
							if isThinking {
								canMerge = state.currentKind == "thinking" && last.Thinking != nil && last.Thinking.ThinkingSignature == nil
							} else {
								canMerge = state.currentKind == "text" && last.Text != nil && last.Text.TextSignature == nil
							}
						}
						if !canMerge {
							state.closeCurrentBlock(output, writer)
							if isThinking {
								output.Content = append(output.Content, googleContent("thinking", nil, &types.ThinkingContent{}, nil))
								state.currentKind = "thinking"
								googleStreamEvent(writer, "thinking_start", map[string]any{"contentIndex": len(output.Content) - 1, "partial": output})
							} else {
								output.Content = append(output.Content, googleContent("text", &types.TextContent{}, nil, nil))
								state.currentKind = "text"
								googleStreamEvent(writer, "text_start", map[string]any{"contentIndex": len(output.Content) - 1, "partial": output})
							}
						}
						index := len(output.Content) - 1
						if isThinking {
							block := output.Content[index].Thinking
							block.Thinking += text
							if hasSignature {
								block.ThinkingSignature = &signature
							}
							googleStreamEvent(writer, "thinking_delta", map[string]any{"contentIndex": index, "delta": text, "partial": output})
						} else {
							block := output.Content[index].Text
							block.Text += text
							if hasSignature {
								block.TextSignature = &signature
							}
							googleStreamEvent(writer, "text_delta", map[string]any{"contentIndex": index, "delta": text, "partial": output})
						}
					}
					functionCall, present := partObject["functionCall"]
					if present {
						state.closeCurrentBlock(output, writer)
						call := googleObject(functionCall)
						name, _ := googleString(functionCall, "name")
						providedID, hasID := googleString(functionCall, "id")
						needsNewID := !hasID
						if hasID {
							for _, block := range output.Content {
								if block.ToolCall != nil && block.ToolCall.ID == providedID {
									needsNewID = true
									break
								}
							}
						}
						id := providedID
						if needsNewID {
							state.toolCallCounter++
							id = fmt.Sprintf("%s_%d_%d", name, time.Now().UnixMilli(), state.toolCallCounter)
						}
						arguments := types.NewOrderedObject()
						args, ok := call["args"].(map[string]any)
						if !ok {
							args = map[string]any{}
						}
						var argumentJSON bytes.Buffer
						encoder := json.NewEncoder(&argumentJSON)
						encoder.SetEscapeHTML(false)
						if err := encoder.Encode(args); err != nil {
							return err
						}
						raw := bytes.TrimSuffix(argumentJSON.Bytes(), []byte("\n"))
						if err := json.Unmarshal(raw, &arguments); err != nil {
							return err
						}
						var signature *string
						if value, ok := googleString(part, "thoughtSignature"); ok {
							signature = &value
						}
						tool := &types.ToolCall{ID: id, Name: name, Arguments: arguments, ThoughtSignature: signature}
						output.Content = append(output.Content, googleContent("toolCall", nil, nil, tool))
						index := len(output.Content) - 1
						googleStreamEvent(writer, "toolcall_start", map[string]any{"contentIndex": index, "partial": output})
						googleStreamEvent(writer, "toolcall_delta", map[string]any{"contentIndex": index, "delta": string(raw), "partial": output})
						googleStreamEvent(writer, "toolcall_end", map[string]any{"contentIndex": index, "toolCall": tool, "partial": output})
					}
				}
			}
		}
		if finishReason, ok := googleString(candidate, "finishReason"); ok {
			reason, err := mapGoogleStopReason(finishReason)
			if err != nil {
				return err
			}
			output.StopReason = reason
			for _, block := range output.Content {
				if block.ToolCall != nil {
					output.StopReason = types.StopReasonToolUse
					break
				}
			}
			if output.StopReason == types.StopReasonError {
				output.StopReasonRaw = &finishReason
			}
		}
	}
	if usage, ok := googleObject(chunk)["usageMetadata"]; ok {
		prompt := googleUint(usage, "promptTokenCount")
		cached := googleUint(usage, "cachedContentTokenCount")
		outputCount := googleUint(usage, "candidatesTokenCount") + googleUint(usage, "thoughtsTokenCount")
		input := uint64(0)
		if prompt > cached {
			input = prompt - cached
		}
		output.Usage = types.Usage{Input: input, Output: outputCount, CacheRead: cached, TotalTokens: googleUint(usage, "totalTokenCount")}
		CalculateCost(model, &output.Usage, nil)
	}
	return nil
}
func (state *GoogleStreamState) Finish(output *AssistantMessage, writer *AssistantMessageEventWriter) {
	state.closeCurrentBlock(output, writer)
}
