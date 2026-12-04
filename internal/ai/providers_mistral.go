package ai

import (
	"encoding/json"
	"fmt"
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
