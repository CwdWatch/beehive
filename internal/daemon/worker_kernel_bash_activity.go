package daemon

import (
	"context"
	"encoding/json"
)

type kernelBashActivityEngine interface {
	BashActivity(context.Context, string, *string, uint64) (any, error)
}

// HandleKernelBashActivity returns a kernel bash activity result with the Rust worker's wire fields.
func (w *Worker) HandleKernelBashActivity(ctx context.Context, command string, payload json.RawMessage) DaemonResponse {
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	engine, ok := w.Engine.(kernelBashActivityEngine)
	if !ok {
		return responseFailure(nil, command, "Kernel is not running", nil)
	}
	action := ""
	switch command {
	case "list_kernel_bash":
		action = "list"
	case "tail_kernel_bash":
		action = "tail"
	case "kill_kernel_bash":
		action = "kill"
	default:
		return responseFailure(nil, command, "Unknown kernel bash command", nil)
	}

	var fields map[string]json.RawMessage
	_ = json.Unmarshal(payload, &fields)
	var activityID *string
	if raw, ok := fields["activityId"]; ok {
		var value any
		if json.Unmarshal(raw, &value) == nil {
			if id, ok := value.(string); ok {
				activityID = &id
			}
		}
	}
	if action != "list" && (activityID == nil || *activityID == "") {
		return responseFailure(nil, command, "activityId is required", nil)
	}

	lines := uint64(50)
	if action == "tail" {
		if raw, ok := fields["lines"]; ok {
			var requested *uint64
			if err := json.Unmarshal(raw, &requested); err != nil || requested == nil || *requested < 1 || *requested > 200 {
				return responseFailure(nil, command, "lines must be between 1 and 200", nil)
			}
			lines = *requested
		}
	}
	result, err := engine.BashActivity(ctx, action, activityID, lines)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var resultFields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &resultFields); err == nil && resultFields != nil {
		delete(resultFields, "event")
		delete(resultFields, "status")
		delete(resultFields, "reason")
		delete(resultFields, "id")
		delete(resultFields, "activityId")
		if activityID != nil {
			resultFields["id"], _ = json.Marshal(*activityID)
		}
		return responseSuccess(nil, command, resultFields)
	}
	return responseSuccess(nil, command, json.RawMessage(encoded))
}
