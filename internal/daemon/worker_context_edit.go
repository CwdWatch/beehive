package daemon

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func (w *Worker) HandleSetSessionContext(payload json.RawMessage) DaemonResponse {
	const command = "set_session_context"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var request map[string]json.RawMessage
	if json.Unmarshal(payload, &request) != nil {
		return responseFailure(nil, command, "messages must be a JSON array of messages", nil)
	}
	rawMessages, ok := request["messages"]
	if !ok || len(rawMessages) == 0 || rawMessages[0] != '[' {
		return responseFailure(nil, command, "messages must be a JSON array of messages", nil)
	}
	var messages []json.RawMessage
	if err := json.Unmarshal(rawMessages, &messages); err != nil {
		return responseFailure(nil, command, "messages must be a JSON array of messages", nil)
	}
	var model map[string]any
	if engine, ok := w.Engine.(interface{ SessionModel() (types.Model, error) }); ok {
		if current, err := engine.SessionModel(); err == nil {
			model = map[string]any{"api": current.Api, "provider": current.Provider, "id": current.ID}
		}
	}
	now := NowMillis()
	for i := range messages {
		messages[i] = ContextMessageDefaults(messages[i], model, now)
	}

	parsed, err := parseEditedContext(messages)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}

	w.lockCore()
	if err := ContextEditUnavailableError(w.Core.Busy, w.Core.Compacting); err != nil {
		w.unlockCore()
		return responseFailure(nil, command, err.Error(), nil)
	}
	store := w.Core.Store
	if store == nil {
		w.unlockCore()
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	current := core.BuildSessionContext(store.BranchFileEntries(), store.ActiveLeafID())
	currentMessages := make([]json.RawMessage, 0, len(current.Messages))
	for _, message := range current.Messages {
		encoded, err := json.Marshal(message)
		if err != nil {
			w.unlockCore()
			return responseFailure(nil, command, fmt.Sprintf("Could not encode current context: %v", err), nil)
		}
		currentMessages = append(currentMessages, encoded)
	}
	changed, err := applyEditedContext(store, messages, parsed, currentMessages, time.Now(), nil)
	if err != nil {
		w.unlockCore()
		return responseFailure(nil, command, err.Error(), nil)
	}
	if !changed {
		w.unlockCore()
		return responseSuccess(nil, command, map[string]any{"changed": false})
	}
	w.Core.Compacting = true
	entries := store.BranchFileEntries()
	w.unlockCore()
	w.signalStateChanged()

	engine, ok := w.Engine.(interface {
		RebuildSessionContext([]types.FileEntry, core.GoalBranchReload) error
	})
	if !ok {
		err = fmt.Errorf("session engine cannot rebuild context")
	} else {
		err = engine.RebuildSessionContext(entries, core.GoalBranchReloadSameTimeline)
	}
	w.lockCore()
	w.Core.Compacting = false
	w.unlockCore()
	w.signalStateChanged()
	if err != nil {
		return responseFailure(nil, command, fmt.Sprintf("Context saved, but the live session could not rebuild it: %v", err), nil)
	}
	return responseSuccess(nil, command, map[string]any{"changed": true})
}
