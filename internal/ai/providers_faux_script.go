package ai

import (
	"encoding/json"
	"fmt"

	"github.com/csmoke66/beehive/internal/types"
)

type FauxScript struct {
	Model              FauxModelDefinition
	TokensPerSecond    *float64
	Responses          []FauxResponseStep
	RepeatLastResponse bool
}

func ParseFauxScript(raw json.RawMessage) (FauxScript, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil || root == nil {
		return FauxScript{}, fmt.Errorf("the faux script must be a JSON object")
	}
	str := func(k, def string) string {
		var v string
		if raw := root[k]; len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &v) == nil {
			return v
		}
		return def
	}
	boolean := func(k string) bool { var v bool; _ = json.Unmarshal(root[k], &v); return v }
	uint := func(k string, def uint64) uint64 {
		var v uint64
		raw := root[k]
		if len(raw) > 0 && raw[0] >= '0' && raw[0] <= '9' && json.Unmarshal(raw, &v) == nil {
			return v
		}
		return def
	}
	modelID := str("modelId", "faux-1")
	var modelName *string
	if rawName := root["modelName"]; len(rawName) > 0 && rawName[0] == '"' {
		modelName = fauxStringPtr(str("modelName", ""))
	}
	model := FauxModelDefinition{ID: modelID, Name: modelName, Reasoning: fauxBoolPtr(boolean("reasoning")), Input: nil, ContextWindow: fauxU64Ptr(uint("contextWindow", 128000)), MaxTokens: fauxU64Ptr(uint("maxTokens", 16384))}
	var rate *float64
	var r float64
	if json.Unmarshal(root["tokensPerSecond"], &r) == nil && r > 0 {
		rate = &r
	}
	var entries []json.RawMessage
	if v, ok := root["responses"]; ok {
		if len(v) == 0 || v[0] != '[' || json.Unmarshal(v, &entries) != nil {
			return FauxScript{}, fmt.Errorf("the faux script responses must be an array")
		}
	}
	responses := make([]FauxResponseStep, 0, len(entries))
	for _, entry := range entries {
		step, err := parseFauxScriptStep(entry)
		if err != nil {
			return FauxScript{}, err
		}
		responses = append(responses, step)
	}
	return FauxScript{Model: model, TokensPerSecond: rate, Responses: responses, RepeatLastResponse: boolean("repeatLastResponse")}, nil
}
func parseFauxScriptStep(raw json.RawMessage) (FauxResponseStep, error) {
	var text string
	var blocks []json.RawMessage
	var obj map[string]json.RawMessage
	if len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &text) == nil {
		return FauxResponseStep{Message: ptrAssistant(FauxAssistantTextMessage(text, FauxAssistantMessageOptions{}))}, nil
	}
	if len(raw) == 0 || raw[0] != '{' {
		return FauxResponseStep{}, fmt.Errorf("a faux script response must be a string or object")
	}
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return FauxResponseStep{}, fmt.Errorf("a faux script response must be a string or object")
	}
	content := []types.AssistantContentBlock{}
	if v, ok := obj["content"]; ok && len(v) > 0 && v[0] == '[' && json.Unmarshal(v, &blocks) == nil {
		for _, b := range blocks {
			x, err := parseFauxContentBlock(b)
			if err != nil {
				return FauxResponseStep{}, err
			}
			content = append(content, x)
		}
	} else {
		var t string
		_ = json.Unmarshal(obj["text"], &t)
		content = append(content, FauxText(t))
	}
	var stopReason *types.StopReason
	if rawReason, ok := obj["stopReason"]; ok && len(rawReason) > 0 && rawReason[0] == '"' {
		var name string
		_ = json.Unmarshal(rawReason, &name)
		var reason types.StopReason
		switch name {
		case "stop":
			reason = types.StopReasonStop
		case "length":
			reason = types.StopReasonLength
		case "toolUse":
			reason = types.StopReasonToolUse
		case "error":
			reason = types.StopReasonError
		case "aborted":
			reason = types.StopReasonAborted
		default:
			return FauxResponseStep{}, fmt.Errorf("unknown faux script stopReason %s", name)
		}
		stopReason = &reason
	}
	if stopReason == nil {
		reason := types.StopReasonStop
		for _, b := range content {
			if b.Type == "toolCall" {
				reason = types.StopReasonToolUse
				break
			}
		}
		stopReason = &reason
	}
	stop := *stopReason
	var errorMsg *string
	var em string
	if raw, ok := obj["errorMessage"]; ok && len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &em) == nil {
		errorMsg = &em
	}
	msg := FauxAssistantMessage(content, FauxAssistantMessageOptions{StopReason: &stop, ErrorMessage: errorMsg})
	var delay uint64
	_ = json.Unmarshal(obj["delayMs"], &delay)
	return FauxResponseStep{Message: &msg, DelayMS: delay}, nil
}
func parseFauxContentBlock(raw json.RawMessage) (types.AssistantContentBlock, error) {
	var b map[string]json.RawMessage
	if err := json.Unmarshal(raw, &b); err != nil || b == nil {
		return types.AssistantContentBlock{}, fmt.Errorf("a faux script content block must be an object")
	}
	var kind string
	_ = json.Unmarshal(b["type"], &kind)
	switch kind {
	case "thinking":
		var v string
		if json.Unmarshal(b["thinking"], &v) != nil {
			return types.AssistantContentBlock{}, fmt.Errorf("a thinking block needs thinking text")
		}
		return FauxThinking(v), nil
	case "text":
		var v string
		if json.Unmarshal(b["text"], &v) != nil {
			return types.AssistantContentBlock{}, fmt.Errorf("a text block needs text")
		}
		return FauxText(v), nil
	case "toolCall":
		var name, id string
		if len(b["name"]) == 0 || b["name"][0] != '"' || json.Unmarshal(b["name"], &name) != nil {
			return types.AssistantContentBlock{}, fmt.Errorf("a toolCall block needs a name")
		}
		var idPtr *string
		if len(b["id"]) > 0 && b["id"][0] == '"' && json.Unmarshal(b["id"], &id) == nil {
			idPtr = &id
		}
		args := map[string]json.RawMessage{}
		_ = json.Unmarshal(b["arguments"], &args)
		return FauxToolCall(name, args, idPtr), nil
	case "":
		return types.AssistantContentBlock{}, fmt.Errorf("a faux script content block needs a type")
	default:
		return types.AssistantContentBlock{}, fmt.Errorf("unknown faux script content type %s", kind)
	}
}
func RegisterFauxProviderFromScript(script FauxScript) *FauxProviderRegistration {
	r := RegisterFauxProvider(RegisterFauxProviderOptions{Provider: fauxStringPtr("faux"), Models: []FauxModelDefinition{script.Model}, TokensPerSecond: script.TokensPerSecond})
	r.SetResponses(script.Responses)
	r.SetRepeatLastResponse(script.RepeatLastResponse)
	return r
}
func ptrAssistant(m types.AssistantMessage) *types.AssistantMessage { return &m }
