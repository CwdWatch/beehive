package daemon

import "encoding/json"

// RLMChildCancelResult is the cancel command's wire data.
type RLMChildCancelResult struct {
	Cancelled bool `json:"cancelled"`
}

// RLMChildDeleteResult preserves the optional running refusal reason.
type RLMChildDeleteResult struct {
	Deleted bool   `json:"deleted"`
	Reason  string `json:"reason,omitempty"`
}

// RLMMaxDepthInput is the decoded session depth update.
type RLMMaxDepthInput struct {
	MaxDepth uint64 `json:"maxDepth"`
	Global   bool   `json:"global"`
}

// ParseRLMChildID validates the required childId payload field.
func ParseRLMChildID(payload json.RawMessage, command string) (string, error) {
	var p struct {
		ChildID string `json:"childId"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return "", err
	}
	if p.ChildID == "" {
		return "", requiredFieldError(command, "childId")
	}
	return p.ChildID, nil
}

type requiredFieldError string

func (e requiredFieldError) Error() string { return string(e) }

// ParseRLMMaxDepth enforces the unsigned non-negative integer wire contract.
func ParseRLMMaxDepth(payload json.RawMessage) (RLMMaxDepthInput, error) {
	var p struct {
		MaxDepth json.RawMessage `json:"maxDepth"`
		Global   bool            `json:"global"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return RLMMaxDepthInput{}, err
	}
	var depth uint64
	if len(p.MaxDepth) == 0 || json.Unmarshal(p.MaxDepth, &depth) != nil {
		return RLMMaxDepthInput{}, requiredFieldError("RLM max depth must be a non-negative integer.")
	}
	return RLMMaxDepthInput{MaxDepth: depth, Global: p.Global}, nil
}

// DeleteRLMSubagentResult maps the engine's three non-error outcomes onto wire data.
func DeleteRLMSubagentResult(outcome string) RLMChildDeleteResult {
	switch outcome {
	case "deleted":
		return RLMChildDeleteResult{Deleted: true}
	case "running":
		return RLMChildDeleteResult{Reason: "running"}
	default:
		return RLMChildDeleteResult{}
	}
}
