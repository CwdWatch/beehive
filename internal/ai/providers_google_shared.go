package ai

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

const APIGoogleGenerativeAI = "google-generative-ai"
const APIGoogleVertex = "google-vertex"

type GoogleThinkingLevel uint8

const (
	GoogleThinkingLevelUnspecified GoogleThinkingLevel = iota
	GoogleThinkingMinimal
	GoogleThinkingLow
	GoogleThinkingMedium
	GoogleThinkingHigh
)

func (v GoogleThinkingLevel) String() string {
	switch v {
	case GoogleThinkingLevelUnspecified:
		return "THINKING_LEVEL_UNSPECIFIED"
	case GoogleThinkingMinimal:
		return "MINIMAL"
	case GoogleThinkingLow:
		return "LOW"
	case GoogleThinkingMedium:
		return "MEDIUM"
	case GoogleThinkingHigh:
		return "HIGH"
	}
	return ""
}

type GoogleBudgetThinkingLevel uint8

const (
	GoogleBudgetMinimal GoogleBudgetThinkingLevel = iota
	GoogleBudgetLow
	GoogleBudgetMedium
	GoogleBudgetHigh
)

func (v GoogleBudgetThinkingLevel) budgetKey() string {
	switch v {
	case GoogleBudgetMinimal:
		return "minimal"
	case GoogleBudgetLow:
		return "low"
	case GoogleBudgetMedium:
		return "medium"
	case GoogleBudgetHigh:
		return "high"
	}
	return ""
}
func GetGoogleThinkingBudget(modelID string, effort GoogleBudgetThinkingLevel, custom *ThinkingBudgets) int64 {
	if custom != nil {
		var v *uint64
		switch effort {
		case GoogleBudgetMinimal:
			v = custom.Minimal
		case GoogleBudgetLow:
			v = custom.Low
		case GoogleBudgetMedium:
			v = custom.Medium
		case GoogleBudgetHigh:
			v = custom.High
		}
		if v != nil {
			return int64(*v)
		}
	}
	var values [4]int64
	switch {
	case strings.Contains(modelID, "2.5-pro"):
		values = [4]int64{128, 2048, 8192, 32768}
	case strings.Contains(modelID, "2.5-flash-lite"):
		values = [4]int64{512, 2048, 8192, 24576}
	case strings.Contains(modelID, "2.5-flash"):
		values = [4]int64{128, 2048, 8192, 24576}
	default:
		return -1
	}
	if int(effort) > 3 {
		return -1
	}
	return values[effort]
}
func IsGoogleThinkingPart(part json.RawMessage) bool {
	var v struct {
		Thought bool `json:"thought"`
	}
	_ = json.Unmarshal(part, &v)
	return v.Thought
}
func isValidGoogleThoughtSignature(s *string) bool {
	if s == nil || *s == "" || len(*s)%4 != 0 {
		return false
	}
	for _, b := range []byte(*s) {
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '+' || b == '/' || b == '=') {
			return false
		}
	}
	return true
}
func resolveGoogleThoughtSignature(same bool, s *string) *string {
	if same && isValidGoogleThoughtSignature(s) {
		v := *s
		return &v
	}
	return nil
}
func RequiresGoogleToolCallID(modelID string) bool {
	return strings.HasPrefix(modelID, "claude-") || strings.HasPrefix(modelID, "gpt-oss-")
}
func geminiMajorVersion(modelID string) *uint64 {
	s := strings.ToLower(modelID)
	s = strings.TrimPrefix(s, "gemini")
	s = strings.TrimPrefix(s, "-live")
	s = strings.TrimPrefix(s, "-")
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return nil
	}
	var n uint64
	for _, c := range s[:i] {
		n = n*10 + uint64(c-'0')
	}
	return &n
}
func supportsMultimodalFunctionResponse(modelID string) bool {
	v := geminiMajorVersion(modelID)
	return v == nil || *v >= 3
}

const (
	StopReasonStop    StopReason = "stop"
	StopReasonLength  StopReason = "length"
	StopReasonToolUse StopReason = "toolUse"
	StopReasonError   StopReason = "error"
)

func mapGoogleToolChoice(choice string) string {
	switch choice {
	case "none":
		return "NONE"
	case "any":
		return "ANY"
	default:
		return "AUTO"
	}
}
func mapGoogleStopReason(reason string) (StopReason, error) {
	switch reason {
	case "STOP":
		return StopReasonStop, nil
	case "MAX_TOKENS":
		return StopReasonLength, nil
	case "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "SAFETY", "IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION", "IMAGE_OTHER", "RECITATION", "FINISH_REASON_UNSPECIFIED", "OTHER", "LANGUAGE", "MALFORMED_FUNCTION_CALL", "UNEXPECTED_TOOL_CALL", "NO_IMAGE":
		return StopReasonError, nil
	default:
		return "", fmt.Errorf("Unhandled stop reason: %s", reason)
	}
}

func isGemma4Model(id string) bool {
	s := strings.ToLower(id)
	return strings.Contains(s, "gemma-4") || strings.Contains(s, "gemma4")
}
func isGemini3ProModel(id string) bool {
	s := strings.ToLower(id)
	i := strings.Index(s, "gemini-3")
	if i < 0 {
		return false
	}
	rest := s[i+len("gemini-3"):]
	if strings.HasPrefix(rest, ".") {
		rest = rest[1:]
		n := 0
		for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
			n++
		}
		if n == 0 {
			return false
		}
		rest = rest[n:]
	}
	return strings.HasPrefix(rest, "-pro")
}
func usesGoogleThinkingLevels(modelID string) bool {
	s := strings.ToLower(modelID)
	for _, major := range []string{"1", "2"} {
		needle := "gemini-" + major
		from := 0
		for from < len(s) {
			i := strings.Index(s[from:], needle)
			if i < 0 {
				break
			}
			i += from
			rest := s[i+len(needle):]
			if strings.HasPrefix(rest, ".") {
				rest = rest[1:]
				n := 0
				for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
					n++
				}
				if n == 0 {
					from = i + 1
					continue
				}
				rest = rest[n:]
			}
			if rest == "" || strings.HasPrefix(rest, "-") {
				return false
			}
			from = i + 1
		}
	}
	return true
}

func convertGoogleMessages(model *Model, context *Context) []any {
	if context == nil {
		return nil
	}
	normalize := func(id string, model *types.Model, _ *types.AssistantMessage) *string {
		if !RequiresGoogleToolCallID(model.ID) {
			return &id
		}
		var result strings.Builder
		for _, r := range id {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
				result.WriteRune(r)
			} else {
				result.WriteByte('_')
			}
			if result.Len() >= 64 {
				break
			}
		}
		value := result.String()
		return &value
	}
	transformed := transformMessagesWithNormalizer(context.Messages, model, normalize)
	contents := make([]any, 0, len(transformed))
	for _, message := range transformed {
		switch {
		case message.User != nil:
			user := message.User
			if user.Content.Blocks == nil {
				contents = append(contents, map[string]any{"role": "user", "parts": []any{map[string]any{"text": SanitizeSurrogates(user.Content.Text)}}})
				continue
			}
			parts := make([]any, 0, len(user.Content.Blocks))
			for _, block := range user.Content.Blocks {
				payload := UserBlockPayloadFor(block)
				switch payload.Kind {
				case "text":
					parts = append(parts, map[string]any{"text": SanitizeSurrogates(payload.Text)})
				case "image":
					parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": payload.MimeType, "data": payload.Data}})
				case "video":
					parts = append(parts, map[string]any{"text": UnsupportedVideoPlaceholder})
				case "opaque":
					parts = append(parts, map[string]any{"text": SanitizeSurrogates(payload.Opaque)})
				}
			}
			if len(parts) > 0 {
				contents = append(contents, map[string]any{"role": "user", "parts": parts})
			}
		case message.Assistant != nil:
			assistant := message.Assistant
			same := assistant.Provider == model.Provider && assistant.Model == model.ID
			parts := make([]any, 0, len(assistant.Content))
			for _, block := range assistant.Content {
				switch {
				case block.Text != nil:
					sig := resolveGoogleThoughtSignature(same, block.Text.TextSignature)
					if strings.TrimSpace(block.Text.Text) == "" && sig == nil {
						continue
					}
					part := map[string]any{"text": SanitizeSurrogates(block.Text.Text)}
					if sig != nil {
						part["thoughtSignature"] = *sig
					}
					parts = append(parts, part)
				case block.Thinking != nil:
					sig := resolveGoogleThoughtSignature(same, block.Thinking.ThinkingSignature)
					if strings.TrimSpace(block.Thinking.Thinking) == "" && sig == nil {
						continue
					}
					part := map[string]any{"text": SanitizeSurrogates(block.Thinking.Thinking)}
					if same {
						part["thought"] = true
						if sig != nil {
							part["thoughtSignature"] = *sig
						}
					}
					parts = append(parts, part)
				case block.ToolCall != nil:
					call := block.ToolCall
					function := map[string]any{"name": call.Name, "args": call.Arguments}
					if RequiresGoogleToolCallID(model.ID) {
						function["id"] = call.ID
					}
					part := map[string]any{"functionCall": function}
					if sig := resolveGoogleThoughtSignature(same, call.ThoughtSignature); sig != nil {
						part["thoughtSignature"] = *sig
					}
					parts = append(parts, part)
				}
			}
			if len(parts) > 0 {
				contents = append(contents, map[string]any{"role": "model", "parts": parts})
			}
		case message.ToolResult != nil:
			result := message.ToolResult
			texts := make([]string, 0, len(result.Content))
			images := make([]any, 0)
			for _, block := range result.Content {
				payload := UserBlockPayloadFor(block)
				switch payload.Kind {
				case "text":
					texts = append(texts, payload.Text)
				case "video":
					texts = append(texts, UnsupportedVideoPlaceholder)
				case "image":
					if SupportsImageInput(model) {
						images = append(images, map[string]any{"inlineData": map[string]any{"mimeType": payload.MimeType, "data": payload.Data}})
					}
				}
			}
			text := strings.Join(texts, "\n")
			var response any
			if text != "" {
				response = SanitizeSurrogates(text)
			} else if len(images) > 0 {
				response = "(see attached image)"
			} else {
				response = ""
			}
			responseValue := map[string]any{"output": response}
			if result.IsError {
				responseValue = map[string]any{"error": response}
			}
			function := map[string]any{"name": result.ToolName, "response": responseValue}
			multi := supportsMultimodalFunctionResponse(model.ID)
			if len(images) > 0 && multi {
				function["parts"] = images
			}
			if RequiresGoogleToolCallID(model.ID) {
				function["id"] = result.ToolCallID
			}
			part := map[string]any{"functionResponse": function}
			merged := false
			if len(contents) > 0 {
				last, ok := contents[len(contents)-1].(map[string]any)
				if ok && last["role"] == "user" {
					parts, _ := last["parts"].([]any)
					hasFunctionResponse := false
					for _, candidate := range parts {
						if item, ok := candidate.(map[string]any); ok {
							if _, present := item["functionResponse"]; present {
								hasFunctionResponse = true
								break
							}
						}
					}
					if hasFunctionResponse {
						last["parts"] = append(parts, part)
						merged = true
					}
				}
			}
			if !merged {
				contents = append(contents, map[string]any{"role": "user", "parts": []any{part}})
			}
			if len(images) > 0 && !multi {
				contents = append(contents, map[string]any{"role": "user", "parts": []any{map[string]any{"text": "Tool result image:"}}})
			}
		}
	}
	return contents
}

func sanitizeGoogleOpenAPISchema(value any) any {
	switch node := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(node))
		for key, item := range node {
			switch key {
			case "$schema", "$id", "$anchor", "$dynamicAnchor", "$vocabulary", "$comment", "$defs", "definitions":
				continue
			}
			result[key] = sanitizeGoogleOpenAPISchema(item)
		}
		return result
	case []any:
		result := make([]any, len(node))
		for i, item := range node {
			result[i] = sanitizeGoogleOpenAPISchema(item)
		}
		return result
	default:
		return value
	}
}
func convertGoogleTools(tools []Tool, useParameters bool) []any {
	if len(tools) == 0 {
		return nil
	}
	declarations := make([]any, 0, len(tools))
	for _, tool := range tools {
		entry := map[string]any{"name": tool.Name, "description": tool.Description}
		var schema any
		decoder := json.NewDecoder(bytes.NewReader(tool.Parameters))
		decoder.UseNumber()
		if !json.Valid(tool.Parameters) || decoder.Decode(&schema) != nil {
			schema = map[string]any{}
		}
		if useParameters {
			entry["parameters"] = sanitizeGoogleOpenAPISchema(schema)
		} else {
			entry["parametersJsonSchema"] = schema
		}
		declarations = append(declarations, entry)
	}
	return []any{map[string]any{"functionDeclarations": declarations}}
}

func mappedGoogleThinkingLevel(model *Model, level types.ModelThinkingLevel) (GoogleThinkingLevel, bool) {
	if model == nil {
		return 0, false
	}
	value, ok := model.ThinkingLevelMap[level]
	if !ok || value == nil {
		return 0, false
	}
	switch strings.ToUpper(*value) {
	case "MINIMAL":
		return GoogleThinkingMinimal, true
	case "LOW":
		return GoogleThinkingLow, true
	case "MEDIUM":
		return GoogleThinkingMedium, true
	case "HIGH":
		return GoogleThinkingHigh, true
	default:
		return 0, false
	}
}
func GetGoogleThinkingLevel(effort types.ModelThinkingLevel, model *Model) GoogleThinkingLevel {
	if level, ok := mappedGoogleThinkingLevel(model, effort); ok {
		return level
	}
	if model != nil && isGemini3ProModel(model.ID) {
		if effort == types.ThinkingLevelMinimal || effort == types.ThinkingLevelLow {
			return GoogleThinkingLow
		}
		return GoogleThinkingHigh
	}
	if model != nil && isGemma4Model(model.ID) {
		if effort == types.ThinkingLevelMinimal || effort == types.ThinkingLevelLow {
			return GoogleThinkingMinimal
		}
		return GoogleThinkingHigh
	}
	switch effort {
	case types.ThinkingLevelMinimal, types.ThinkingLevelLow:
		return GoogleThinkingLow
	case types.ThinkingLevelMedium:
		return GoogleThinkingMedium
	default:
		return GoogleThinkingHigh
	}
}
func GetGoogleBudgetThinkingLevel(effort types.ModelThinkingLevel) GoogleBudgetThinkingLevel {
	switch effort {
	case types.ThinkingLevelMinimal:
		return GoogleBudgetMinimal
	case types.ThinkingLevelLow:
		return GoogleBudgetLow
	case types.ThinkingLevelMedium:
		return GoogleBudgetMedium
	default:
		return GoogleBudgetHigh
	}
}
func GetDisabledGoogleThinkingConfig(model *Model) map[string]any {
	if model == nil || !usesGoogleThinkingLevels(model.ID) {
		return map[string]any{"thinkingBudget": 0}
	}
	if minimum := types.MinimumReasoning(model); minimum != nil {
		if level, ok := mappedGoogleThinkingLevel(model, *minimum); ok {
			return map[string]any{"thinkingLevel": level.String()}
		}
	}
	if isGemma4Model(model.ID) {
		return map[string]any{"thinkingLevel": "MINIMAL"}
	}
	return map[string]any{"thinkingLevel": "LOW"}
}
