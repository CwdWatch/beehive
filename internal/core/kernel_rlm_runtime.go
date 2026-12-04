package core

import (
	"fmt"
	"strings"
	"unicode"
)

var ThinkingLevels = [...]string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

const DefaultRLMModelSearchLimit = 8
const MaxRLMModelSearchLimit = 20
const rlmSubagentSessionNameMaxLength = 64

type RlmModelInfo struct{ Provider, ID, Name string }

func (m RlmModelInfo) Selector() string { return m.Provider + "/" + m.ID }

type RlmModelMatch struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Selector string `json:"selector"`
}

func normalizeRlmName(value *string, operation string) (*string, error) {
	if value == nil {
		return nil, nil
	}
	name := strings.TrimSpace(*value)
	if name == "" {
		return nil, fmt.Errorf("%s name must not be empty", operation)
	}
	if len([]rune(name)) > rlmSubagentSessionNameMaxLength {
		return nil, fmt.Errorf("%s name must be at most 64 characters", operation)
	}
	return &name, nil
}
func NormalizeRequestedRlmSubagentSessionName(value *string, operation string) (*string, error) {
	return normalizeRlmName(value, operation)
}
func NormalizeRequestedRlmSubagentThinkingLevel(value *string, operation string) (*string, error) {
	if value == nil {
		return nil, nil
	}
	v := strings.ToLower(strings.TrimSpace(*value))
	for _, x := range ThinkingLevels {
		if x == v {
			return &x, nil
		}
	}
	return nil, fmt.Errorf("%s thinking must be one of: %s", operation, strings.Join(ThinkingLevels[:], ", "))
}
func NormalizeRequestedRlmSubagentModel(value *string, operation string) (*string, error) {
	if value == nil {
		return nil, nil
	}
	v := strings.TrimSpace(*value)
	if v == "" {
		return nil, fmt.Errorf("%s model must not be empty", operation)
	}
	return &v, nil
}
func CreateDefaultRlmSubagentSessionName(prompt, childID string) string {
	slug := slugifyRlm(prompt)
	id := strings.TrimPrefix(childID, "sub-")
	var b strings.Builder
	for _, r := range id {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	id = b.String()
	if len([]rune(id)) >= 8 {
		id = string([]rune(id)[len([]rune(id))-8:])
	} else if id == "" {
		id = "child"
	}
	budget := rlmSubagentSessionNameMaxLength - len("subagent--") - len(id)
	if budget < 1 {
		budget = 1
	}
	rs := []rune(slug)
	if len(rs) > budget {
		slug = string(rs[:budget])
	}
	slug = strings.TrimRight(slug, "-")
	if slug == "" {
		slug = "worker"
	}
	return "subagent-" + slug + "-" + id
}
func slugifyRlm(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
		} else {
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}
