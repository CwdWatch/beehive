package ai

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"strings"
)

type bedrockBlockSlot struct {
	kind    string
	index   int
	partial strings.Builder
}
type BedrockStreamState struct{ slots map[uint64]*bedrockBlockSlot }

func NewBedrockStreamState() *BedrockStreamState {
	return &BedrockStreamState{slots: map[uint64]*bedrockBlockSlot{}}
}
func bedrockEvent(w *AssistantMessageEventWriter, typ string, fields map[string]any) {
	fields["type"] = typ
	b, e := json.Marshal(fields)
	if e == nil {
		w.Push(types.AssistantMessageEvent{Type: typ, Raw: b})
	}
}
func bedrockBlock(t string, text *types.TextContent, thinking *types.ThinkingContent, call *types.ToolCall) types.AssistantContentBlock {
	return types.AssistantContentBlock{Type: t, Text: text, Thinking: thinking, ToolCall: call}
}
func bedrockObject(v any) types.OrderedObject {
	b, _ := json.Marshal(v)
	o := types.NewOrderedObject()
	var m map[string]json.RawMessage
	_ = json.Unmarshal(b, &m)
	for k, x := range m {
		o.Set(k, x)
	}
	return o
}
func HandleBedrockEvent(msg EventStreamMessage, model Model, out *AssistantMessage, w *AssistantMessageEventWriter, state *BedrockStreamState, requestID *string) error {
	var body map[string]any
	_ = json.Unmarshal([]byte(strings.TrimSpace(string(msg.Payload))), &body)
	if msg.ExceptionType != nil {
		var m map[string]any
		_ = json.Unmarshal(msg.Payload, &m)
		detail, _ := m["message"].(string)
		if detail == "" {
			detail = "no detail"
		}
		return fmt.Errorf("%s", bedrockExceptionMessage(*msg.ExceptionType, detail))
	}
	get := func(v any, k string) any {
		if m, ok := v.(map[string]any); ok {
			return m[k]
		}
		return nil
	}
	str := func(v any) string { x, _ := v.(string); return x }
	num := func(v any) uint64 {
		x, _ := v.(float64)
		if x > 0 {
			return uint64(x)
		}
		return 0
	}
	if _, ok := body["messageStart"]; ok {
		if str(get(body["messageStart"], "role")) != "assistant" {
			return fmt.Errorf("Unexpected assistant message start but got user message start instead")
		}
		bedrockEvent(w, "start", map[string]any{"partial": out})
		return nil
	}
	if _, ok := body["contentBlockStart"]; ok {
		e := body["contentBlockStart"]
		i := num(get(e, "contentBlockIndex"))
		t := get(get(e, "start"), "toolUse")
		if t != nil {
			c := &types.ToolCall{ID: str(get(t, "toolUseId")), Name: str(get(t, "name")), Arguments: types.NewOrderedObject()}
			out.Content = append(out.Content, bedrockBlock("toolCall", nil, nil, c))
			n := len(out.Content) - 1
			state.slots[i] = &bedrockBlockSlot{kind: "tool", index: n}
			bedrockEvent(w, "toolcall_start", map[string]any{"contentIndex": n, "partial": out})
		}
		return nil
	}
	if _, ok := body["contentBlockDelta"]; ok {
		e := body["contentBlockDelta"]
		i := num(get(e, "contentBlockIndex"))
		d := get(e, "delta")
		if text := str(get(d, "text")); text != "" {
			s := state.slots[i]
			if s == nil {
				out.Content = append(out.Content, bedrockBlock("text", &types.TextContent{}, nil, nil))
				s = &bedrockBlockSlot{kind: "text", index: len(out.Content) - 1}
				state.slots[i] = s
				bedrockEvent(w, "text_start", map[string]any{"contentIndex": s.index, "partial": out})
			}
			if s.kind == "text" {
				out.Content[s.index].Text.Text += text
				bedrockEvent(w, "text_delta", map[string]any{"contentIndex": s.index, "delta": text, "partial": out})
			}
			return nil
		}
		if ti := get(d, "toolUse"); ti != nil {
			if s := state.slots[i]; s != nil && s.kind == "tool" {
				x := str(get(ti, "input"))
				s.partial.WriteString(x)
				var a map[string]json.RawMessage
				if json.Unmarshal([]byte(s.partial.String()), &a) == nil {
					o := types.NewOrderedObject()
					for k, v := range a {
						o.Set(k, v)
					}
					out.Content[s.index].ToolCall.Arguments = o
				}
				bedrockEvent(w, "toolcall_delta", map[string]any{"contentIndex": s.index, "delta": x, "partial": out})
			}
			return nil
		}
		if r := get(d, "reasoningContent"); r != nil {
			s := state.slots[i]
			if s == nil {
				sig := ""
				out.Content = append(out.Content, bedrockBlock("thinking", nil, &types.ThinkingContent{ThinkingSignature: &sig}, nil))
				s = &bedrockBlockSlot{kind: "thinking", index: len(out.Content) - 1}
				state.slots[i] = s
				bedrockEvent(w, "thinking_start", map[string]any{"contentIndex": s.index, "partial": out})
			}
			if s.kind != "thinking" {
				return nil
			}
			b := out.Content[s.index].Thinking
			if x := str(get(r, "text")); x != "" {
				b.Thinking += x
				bedrockEvent(w, "thinking_delta", map[string]any{"contentIndex": s.index, "delta": x, "partial": out})
			}
			if x := str(get(r, "signature")); x != "" {
				*b.ThinkingSignature += x
			}
			if x := str(get(r, "redactedContent")); x != "" {
				old, _ := base64.StdEncoding.DecodeString(*b.ThinkingSignature)
				v, e := base64.StdEncoding.DecodeString(x)
				if e != nil {
					return e
				}
				*b.ThinkingSignature = base64.StdEncoding.EncodeToString(append(old, v...))
				z := true
				b.Redacted = &z
			}
			return nil
		}
	}
	if _, ok := body["contentBlockStop"]; ok {
		e := body["contentBlockStop"]
		i := num(get(e, "contentBlockIndex"))
		s := state.slots[i]
		if s == nil {
			return nil
		}
		delete(state.slots, i)
		switch s.kind {
		case "text":
			b := out.Content[s.index].Text
			bedrockEvent(w, "text_end", map[string]any{"contentIndex": s.index, "content": b.Text, "partial": out})
		case "thinking":
			b := out.Content[s.index].Thinking
			bedrockEvent(w, "thinking_end", map[string]any{"contentIndex": s.index, "content": b.Thinking, "partial": out})
		case "tool":
			bedrockEvent(w, "toolcall_end", map[string]any{"contentIndex": s.index, "toolCall": out.Content[s.index].ToolCall, "partial": out})
		}
		return nil
	}
	if _, ok := body["messageStop"]; ok {
		e := body["messageStop"]
		reason := str(get(e, "stopReason"))
		switch reason {
		case "end_turn", "stop_sequence", "pause_turn":
			out.StopReason = types.StopReasonStop
		case "max_tokens":
			out.StopReason = types.StopReasonLength
		case "tool_use":
			out.StopReason = types.StopReasonToolUse
		case "refusal", "sensitive":
			out.StopReason = types.StopReasonError
			out.StopReasonRaw = &reason
		default:
			out.StopReason = types.StopReasonError
			out.StopReasonRaw = &reason
		}
		return nil
	}
	if _, ok := body["metadata"]; ok {
		u := get(body["metadata"], "usage")
		if u != nil {
			out.Usage.Input = num(get(u, "inputTokens"))
			out.Usage.Output = num(get(u, "outputTokens"))
			out.Usage.CacheRead = num(get(u, "cacheReadInputTokens"))
			out.Usage.CacheWrite = num(get(u, "cacheWriteInputTokens"))
			out.Usage.TotalTokens = num(get(u, "totalTokens"))
			if out.Usage.TotalTokens == 0 {
				out.Usage.TotalTokens = out.Usage.Input + out.Usage.Output
			}
			CalculateCost(&model, &out.Usage, nil)
		}
	}
	return nil
}
