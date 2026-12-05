package daemon

import (
	"encoding/json"

	"github.com/csmoke66/beehive/internal/core"
)

func (w *Worker) HandleSetAutoRetry(payload json.RawMessage) DaemonResponse {
	const command = "set_auto_retry"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var input struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal(payload, &input); err != nil || input.Enabled == nil {
		return responseFailure(nil, command, "set_auto_retry requires enabled", nil)
	}
	state := w.Snapshot()
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(state.CWD, w.Config.AgentDir))
	if err := settings.SetRetryEnabled(*input.Enabled); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	return responseSuccess(nil, command, nil)
}
