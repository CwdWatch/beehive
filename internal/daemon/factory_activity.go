package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// FactoryActivityInput mirrors the session-addressed factory action payload.
type FactoryActivityInput struct {
	Action    string  `json:"action"`
	RunID     *string `json:"runId"`
	SpecID    *string `json:"specId"`
	TimeoutMS *uint64 `json:"timeoutMs"`
}

// ParseFactoryActivityInput preserves the protocol's tolerant optional-field parsing.
func ParseFactoryActivityInput(payload json.RawMessage) (FactoryActivityInput, error) {
	var fields map[string]json.RawMessage
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return FactoryActivityInput{}, fmt.Errorf("unexpected end of JSON input")
	}
	if trimmed[0] != '{' {
		return FactoryActivityInput{}, requiredFieldError("action is required")
	}
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return FactoryActivityInput{}, err
	}
	var input FactoryActivityInput
	_ = json.Unmarshal(fields["action"], &input.Action)
	if raw := bytes.TrimSpace(fields["runId"]); len(raw) > 0 && raw[0] == '"' {
		_ = json.Unmarshal(raw, &input.RunID)
	}
	if raw := bytes.TrimSpace(fields["specId"]); len(raw) > 0 && raw[0] == '"' {
		_ = json.Unmarshal(raw, &input.SpecID)
	}
	if raw := bytes.TrimSpace(fields["timeoutMs"]); len(raw) > 0 && raw[0] >= '0' && raw[0] <= '9' {
		_ = json.Unmarshal(raw, &input.TimeoutMS)
	}
	if input.Action == "" {
		return input, requiredFieldError("action is required")
	}
	return input, nil
}

// FactoryActivityListsRuns identifies the unscoped graph request.
func FactoryActivityListsRuns(input FactoryActivityInput) bool {
	return input.Action == "graph" && input.RunID == nil && input.SpecID == nil
}

// FactoryActivityFallback is the kernel-less graph response with stored spec count.
func FactoryActivityFallback(input FactoryActivityInput, specCount int) map[string]any {
	result := map[string]any{"runs": []any{}}
	if FactoryActivityListsRuns(input) {
		result["factorySpecs"] = specCount
	}
	return result
}

// AdvertisedFactoryCapabilities removes the optional lane unless enabled.
func AdvertisedFactoryCapabilities(defaults []string, enabled bool) []string {
	out := make([]string, 0, len(defaults))
	for _, capability := range defaults {
		if enabled || capability != "factory_activity" {
			out = append(out, capability)
		}
	}
	return out
}

type factoryActivityEngine interface {
	FactoryActivity(context.Context, string, *string, *string, *uint64) (any, error)
}

// HandleFactoryActivity sends a single action to the existing session kernel.
func (w *Worker) HandleFactoryActivity(ctx context.Context, payload json.RawMessage) DaemonResponse {
	const command = "factory_activity"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	input, err := ParseFactoryActivityInput(payload)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var result any
	if engine, ok := w.Engine.(factoryActivityEngine); ok {
		result, err = engine.FactoryActivity(ctx, input.Action, input.RunID, input.SpecID, input.TimeoutMS)
	} else {
		err = fmt.Errorf("%s", types.KernelNotRunningMessage)
	}
	listsRuns := FactoryActivityListsRuns(input)
	if err != nil && listsRuns && err.Error() == types.KernelNotRunningMessage {
		result, err = FactoryActivityFallback(input, 0), nil
	}
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	data, err := factoryActivityResultMap(result)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	if listsRuns {
		data["factorySpecs"] = w.storedFactorySpecCount()
	}
	return responseSuccess(nil, command, data)
}

func factoryActivityResultMap(result any) (map[string]any, error) {
	if raw, ok := result.(json.RawMessage); ok {
		var data map[string]any
		if err := json.Unmarshal(raw, &data); err != nil {
			return nil, fmt.Errorf("invalid factory activity response: %w", err)
		}
		if data == nil {
			return map[string]any{}, nil
		}
		return data, nil
	}
	if data, ok := result.(map[string]any); ok {
		copy := make(map[string]any, len(data))
		for key, value := range data {
			copy[key] = value
		}
		return copy, nil
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("invalid factory activity response: %w", err)
	}
	var data map[string]any
	if err := json.Unmarshal(encoded, &data); err != nil {
		return nil, fmt.Errorf("invalid factory activity response: %w", err)
	}
	if data == nil {
		return map[string]any{}, nil
	}
	return data, nil
}

func (w *Worker) storedFactorySpecCount() int {
	w.Mu.Lock()
	var sessionLog string
	if w.Core != nil && w.Core.Store != nil {
		sessionLog = w.Core.Store.Path
	}
	w.Mu.Unlock()
	if sessionLog == "" {
		return 0
	}
	artifactDir := core.SessionArtifactDirForLog(sessionLog)
	if artifactDir == nil {
		return 0
	}
	localHarnessDir := filepath.Join(*artifactDir, core.HARNESS_STATE_DIR_NAME)
	state := core.LoadHarnessState(localHarnessDir, core.HarnessScopeLocal)
	return len(state.Entries[core.RefinementKindFactory])
}
