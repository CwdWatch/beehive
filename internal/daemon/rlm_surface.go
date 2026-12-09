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
	message := command + " requires a childId"
	var object map[string]json.RawMessage
	if err := json.Unmarshal(payload, &object); err != nil {
		return "", requiredFieldError(message)
	}
	var childID string
	if raw, ok := object["childId"]; !ok || json.Unmarshal(raw, &childID) != nil {
		return "", requiredFieldError(message)
	}
	return childID, nil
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

func (w *Worker) HandleGetRLMMaxDepthStatus() DaemonResponse {
	const command = "get_rlm_max_depth_status"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	engine, ok := w.Engine.(interface{ RLMMaxDepthStatus() map[string]any })
	if !ok {
		return responseFailure(nil, command, "RLM max depth is unavailable", nil)
	}
	return responseSuccess(nil, command, engine.RLMMaxDepthStatus())
}

func (w *Worker) HandleSetRLMMaxDepth(payload json.RawMessage) DaemonResponse {
	const command = "set_rlm_max_depth"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	input, err := ParseRLMMaxDepth(payload)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	engine, ok := w.Engine.(interface{ SetRLMMaxDepth(uint64, bool) *string })
	if !ok {
		return responseFailure(nil, command, "RLM max depth is unavailable", nil)
	}
	if depth, ok := w.Engine.(interface{ RLMDepth() uint32 }); ok && depth.RLMDepth() > 0 {
		return responseFailure(nil, command, "the subagent depth limit belongs to the root session; set it there", nil)
	}
	result := map[string]any{"maxDepth": input.MaxDepth, "source": "chat", "globalSaved": false}
	if input.Global {
		if globalError := engine.SetRLMMaxDepth(input.MaxDepth, true); globalError != nil {
			result["globalError"] = *globalError
		} else {
			result["globalSaved"] = true
		}
	} else {
		engine.SetRLMMaxDepth(input.MaxDepth, false)
	}
	return responseSuccess(nil, command, result)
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

func (w *Worker) HandleCancelRLMChild(payload json.RawMessage) DaemonResponse {
	const command = "cancel_rlm_child"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	childID, err := ParseRLMChildID(payload, command)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	cancelled := false
	if engine, ok := w.Engine.(interface{ CancelRlmChildRun(string) bool }); ok {
		cancelled = engine.CancelRlmChildRun(childID)
	}
	return responseSuccess(nil, command, RLMChildCancelResult{Cancelled: cancelled})
}

func (w *Worker) HandleDeleteRLMSubagent(payload json.RawMessage) DaemonResponse {
	const command = "delete_rlm_subagent"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	childID, err := ParseRLMChildID(payload, command)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	engine, ok := w.Engine.(interface{ DeleteRlmSubagent(string) (string, error) })
	if !ok {
		return responseSuccess(nil, command, DeleteRLMSubagentResult("not_found"))
	}
	outcome, err := engine.DeleteRlmSubagent(childID)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	return responseSuccess(nil, command, DeleteRLMSubagentResult(outcome))
}
