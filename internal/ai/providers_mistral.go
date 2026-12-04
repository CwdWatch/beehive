package ai

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

type MistralReasoningEffort uint8

const (
	MistralReasoningNone MistralReasoningEffort = iota
	MistralReasoningHigh
)

func (e MistralReasoningEffort) String() string {
	if e == MistralReasoningNone {
		return "none"
	}
	return "high"
}

type MistralPromptMode uint8

const MistralPromptModeReasoning MistralPromptMode = 0

func (MistralPromptMode) String() string { return "reasoning" }

type MistralToolChoice struct {
	Kind string
	Name string
}

func (c MistralToolChoice) StringValue() string {
	switch c.Kind {
	case "auto":
		return "auto"
	case "none":
		return "none"
	case "any":
		return "any"
	case "required":
		return "required"
	default:
		return ""
	}
}

func (c MistralToolChoice) MarshalJSON() ([]byte, error) {
	switch c.Kind {
	case "auto", "none", "any", "required":
		return json.Marshal(c.Kind)
	case "tool":
		return json.Marshal(struct {
			Type     string `json:"type"`
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		}{"function", struct {
			Name string `json:"name"`
		}{c.Name}})
	default:
		return nil, fmt.Errorf("unknown Mistral tool choice %q", c.Kind)
	}
}

const mistralToolCallIDLength = 9

func deriveMistralToolCallID(id string, attempt uint32) string {
	var b strings.Builder
	for _, r := range id {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	normalized := b.String()
	if attempt == 0 && len(normalized) == mistralToolCallIDLength {
		return normalized
	}
	seedBase := normalized
	if seedBase == "" {
		seedBase = id
	}
	seed := seedBase
	if attempt > 0 {
		seed = fmt.Sprintf("%s:%d", seedBase, attempt)
	}
	hash := ShortHash(seed)
	var out strings.Builder
	for _, r := range hash {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			out.WriteRune(r)
			if out.Len() == mistralToolCallIDLength {
				break
			}
		}
	}
	return out.String()
}

type MistralToolCallIDNormalizer struct {
	mu      sync.Mutex
	ids     map[string]string
	reverse map[string]string
}

func (n *MistralToolCallIDNormalizer) Normalize(id string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if v, ok := n.ids[id]; ok {
		return v
	}
	if n.ids == nil {
		n.ids = map[string]string{}
		n.reverse = map[string]string{}
	}
	for attempt := uint32(0); ; attempt++ {
		candidate := deriveMistralToolCallID(id, attempt)
		owner, ok := n.reverse[candidate]
		if !ok || owner == id {
			n.ids[id] = candidate
			n.reverse[candidate] = id
			return candidate
		}
	}
}

const APIMistralConversations = "mistral-conversations"

type MistralOptions struct {
	Base            StreamOptions
	ToolChoice      *MistralToolChoice
	PromptMode      *MistralPromptMode
	ReasoningEffort *MistralReasoningEffort
}

func MistralOptionsFromBase(base StreamOptions) MistralOptions { return MistralOptions{Base: base} }
