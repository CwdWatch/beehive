package ai

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

type bedrockBlockSlot struct {
	kind        string
	index       int
	partialJSON *StreamingJSONAccumulator
}
type BedrockStreamState struct{ slots map[uint64]*bedrockBlockSlot }

func NewBedrockStreamState() *BedrockStreamState {
	return &BedrockStreamState{slots: make(map[uint64]*bedrockBlockSlot)}
}
func (state *BedrockStreamState) settlePartialToolCalls(output *AssistantMessage) {
	for _, slot := range state.slots {
		if slot.kind != "tool" || slot.partialJSON == nil {
			continue
		}
		value, ok := slot.partialJSON.Flush()
		if !ok {
			continue
		}
		if object, ok := value.(map[string]any); ok && slot.index < len(output.Content) && output.Content[slot.index].ToolCall != nil {
			output.Content[slot.index].ToolCall.Arguments = bedrockOrderedObject(object)
		}
	}
}
func bedrockEvent(writer *AssistantMessageEventWriter, kind string, fields map[string]any) {
	fields["type"] = kind
	raw, err := json.Marshal(fields)
	if err == nil {
		writer.Push(types.AssistantMessageEvent{Type: kind, Raw: raw})
	}
}
func bedrockBlock(kind string, text *types.TextContent, thinking *types.ThinkingContent, call *types.ToolCall) types.AssistantContentBlock {
	return types.AssistantContentBlock{Type: kind, Text: text, Thinking: thinking, ToolCall: call}
}
func bedrockOrderedObject(value any) types.OrderedObject {
	raw, err := json.Marshal(value)
	if err != nil {
		return types.NewOrderedObject()
	}
	result := types.NewOrderedObject()
	var decoded map[string]json.RawMessage
	if json.Unmarshal(raw, &decoded) != nil {
		return result
	}
	for key, item := range decoded {
		result.Set(key, item)
	}
	return result
}

func HandleBedrockEvent(msg EventStreamMessage, model Model, out *AssistantMessage, writer *AssistantMessageEventWriter, state *BedrockStreamState, requestID *string) error {
	var body any
	if json.Unmarshal([]byte(strings.TrimSpace(string(msg.Payload))), &body) != nil {
		body = nil
	}
	if msg.ExceptionType != nil {
		detail := "no detail"
		if value, ok := body.(map[string]any); ok {
			if text, ok := value["message"].(string); ok && text != "" {
				detail = text
			}
		}
		return fmt.Errorf("%s", bedrockExceptionMessage(*msg.ExceptionType, detail))
	}
	root, ok := body.(map[string]any)
	if !ok {
		return nil
	}
	if msg.EventType != nil {
		if _, wrapped := root[*msg.EventType]; !wrapped {
			root = map[string]any{*msg.EventType: root}
		}
	}
	get := func(object any, key string) any {
		if value, ok := object.(map[string]any); ok {
			return value[key]
		}
		return nil
	}
	str := func(object any, key string) (string, bool) {
		value, exists := object.(map[string]any)
		if !exists {
			return "", false
		}
		text, ok := value[key].(string)
		return text, ok
	}
	uintValue := func(object any, key string) uint64 {
		value, exists := object.(map[string]any)
		if !exists {
			return 0
		}
		number, ok := value[key].(float64)
		if !ok || number < 0 {
			return 0
		}
		return uint64(number)
	}
	eventIndex := func(event any) uint64 { return uintValue(event, "contentBlockIndex") }
	if event, exists := root["messageStart"]; exists {
		role, _ := str(event, "role")
		if role != "assistant" {
			return fmt.Errorf("Unexpected assistant message start but got user message start instead")
		}
		bedrockEvent(writer, "start", map[string]any{"partial": out})
		return nil
	}
	if event, exists := root["contentBlockStart"]; exists {
		index := eventIndex(event)
		tool := get(get(event, "start"), "toolUse")
		if tool != nil {
			call := &types.ToolCall{ID: func() string { v, _ := str(tool, "toolUseId"); return v }(), Name: func() string { v, _ := str(tool, "name"); return v }(), Arguments: types.NewOrderedObject()}
			out.Content = append(out.Content, bedrockBlock("toolCall", nil, nil, call))
			position := len(out.Content) - 1
			state.slots[index] = &bedrockBlockSlot{kind: "tool", index: position, partialJSON: NewStreamingJSONAccumulator("")}
			bedrockEvent(writer, "toolcall_start", map[string]any{"contentIndex": position, "partial": out})
		}
		return nil
	}
	if event, exists := root["contentBlockDelta"]; exists {
		return handleBedrockContentBlockDelta(event, &model, out, writer, state, eventIndex(event), get, str)
	}
	if event, exists := root["contentBlockStop"]; exists {
		index := eventIndex(event)
		slot := state.slots[index]
		if slot == nil {
			return nil
		}
		delete(state.slots, index)
		switch slot.kind {
		case "text":
			block := out.Content[slot.index].Text
			bedrockEvent(writer, "text_end", map[string]any{"contentIndex": slot.index, "content": block.Text, "partial": out})
		case "thinking":
			block := out.Content[slot.index].Thinking
			bedrockEvent(writer, "thinking_end", map[string]any{"contentIndex": slot.index, "content": block.Thinking, "partial": out})
		case "tool":
			if slot.partialJSON != nil {
				partial := slot.partialJSON.Text()
				if parsed := ParseStreamingJSON(&partial); parsed != nil {
					if object, ok := parsed.(map[string]any); ok {
						out.Content[slot.index].ToolCall.Arguments = bedrockOrderedObject(object)
					}
				}
			}
			bedrockEvent(writer, "toolcall_end", map[string]any{"contentIndex": slot.index, "toolCall": out.Content[slot.index].ToolCall, "partial": out})
		}
		return nil
	}
	if event, exists := root["messageStop"]; exists {
		reason, _ := str(event, "stopReason")
		if reason != "" {
			out.StopReason = mapBedrockStopReason(&reason)
			if out.StopReason == types.StopReasonError {
				out.StopReasonRaw = &reason
			}
		} else {
			out.StopReason = mapBedrockStopReason(nil)
		}
		return nil
	}
	if event, exists := root["metadata"]; exists {
		handleBedrockMetadata(event, &model, out, requestID, get, uintValue)
		return nil
	}
	return nil
}

type bedrockLookup func(any, string) any
type bedrockString func(any, string) (string, bool)

func handleBedrockContentBlockDelta(event any, model *Model, out *AssistantMessage, writer *AssistantMessageEventWriter, state *BedrockStreamState, index uint64, get bedrockLookup, str bedrockString) error {
	delta := get(event, "delta")
	if text, ok := str(delta, "text"); ok {
		slot := state.slots[index]
		if slot == nil {
			out.Content = append(out.Content, bedrockBlock("text", &types.TextContent{}, nil, nil))
			slot = &bedrockBlockSlot{kind: "text", index: len(out.Content) - 1}
			state.slots[index] = slot
			bedrockEvent(writer, "text_start", map[string]any{"contentIndex": slot.index, "partial": out})
		}
		if slot.kind != "text" {
			return nil
		}
		out.Content[slot.index].Text.Text += text
		bedrockEvent(writer, "text_delta", map[string]any{"contentIndex": slot.index, "delta": text, "partial": out})
		return nil
	}
	if input, ok := str(get(delta, "toolUse"), "input"); ok {
		if slot := state.slots[index]; slot != nil && slot.kind == "tool" && slot.partialJSON != nil {
			parsed, _ := slot.partialJSON.Append(input)
			if object, ok := parsed.(map[string]any); ok {
				out.Content[slot.index].ToolCall.Arguments = bedrockOrderedObject(object)
			}
			bedrockEvent(writer, "toolcall_delta", map[string]any{"contentIndex": slot.index, "delta": input, "partial": out})
		}
		return nil
	}
	reasoning := get(delta, "reasoningContent")
	if reasoning == nil {
		return nil
	}
	text, textPresent := str(reasoning, "text")
	redacted, redactedPresent := str(reasoning, "redactedContent")
	if slot := state.slots[index]; slot != nil && slot.kind == "thinking" {
		block := out.Content[slot.index].Thinking
		signed := block.ThinkingSignature != nil && *block.ThinkingSignature != ""
		isRedacted := block.Redacted != nil && *block.Redacted
		closed := false
		if redactedPresent {
			closed = signed && !isRedacted
		} else if textPresent {
			closed = signed || isRedacted
		}
		if closed {
			bedrockEvent(writer, "thinking_end", map[string]any{"contentIndex": slot.index, "content": block.Thinking, "partial": out})
			startBedrockThinkingBlock(out, writer, state, index)
		}
	}
	slot := state.slots[index]
	if slot == nil {
		startBedrockThinkingBlock(out, writer, state, index)
		slot = state.slots[index]
	}
	if slot.kind != "thinking" {
		return nil
	}
	block := out.Content[slot.index].Thinking
	if textPresent {
		block.Thinking += text
	}
	if signature, ok := str(reasoning, "signature"); ok {
		if block.ThinkingSignature == nil {
			block.ThinkingSignature = stringPointer("")
		}
		*block.ThinkingSignature += signature
	}
	if redactedPresent {
		base64Encoding := base64.StdEncoding
		current := []byte{}
		var err error
		if block.ThinkingSignature != nil {
			current, err = base64Encoding.DecodeString(*block.ThinkingSignature)
			if err != nil {
				return err
			}
		}
		decoded, err := base64Encoding.DecodeString(redacted)
		if err != nil {
			return err
		}
		current = append(current, decoded...)
		encoded := base64Encoding.EncodeToString(current)
		block.ThinkingSignature = &encoded
		flag := true
		block.Redacted = &flag
	}
	if textPresent {
		bedrockEvent(writer, "thinking_delta", map[string]any{"contentIndex": slot.index, "delta": text, "partial": out})
	}
	return nil
}
func startBedrockThinkingBlock(out *AssistantMessage, writer *AssistantMessageEventWriter, state *BedrockStreamState, index uint64) {
	signature := ""
	out.Content = append(out.Content, bedrockBlock("thinking", nil, &types.ThinkingContent{ThinkingSignature: &signature}, nil))
	position := len(out.Content) - 1
	state.slots[index] = &bedrockBlockSlot{kind: "thinking", index: position}
	bedrockEvent(writer, "thinking_start", map[string]any{"contentIndex": position, "partial": out})
}
func handleBedrockMetadata(event any, model *Model, out *AssistantMessage, requestID *string, get bedrockLookup, num func(any, string) uint64) {
	_ = requestID
	if usage := get(event, "usage"); usage != nil {
		out.Usage.Input = num(usage, "inputTokens")
		out.Usage.Output = num(usage, "outputTokens")
		out.Usage.CacheRead = num(usage, "cacheReadInputTokens")
		out.Usage.CacheWrite = num(usage, "cacheWriteInputTokens")
		total := num(usage, "totalTokens")
		if total > 0 {
			out.Usage.TotalTokens = total
		} else {
			out.Usage.TotalTokens = out.Usage.Input + out.Usage.Output
		}
		CalculateCost(model, &out.Usage, nil)
	}
}
