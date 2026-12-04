package ai

import (
	"encoding/json"
	"fmt"
	"strings"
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
