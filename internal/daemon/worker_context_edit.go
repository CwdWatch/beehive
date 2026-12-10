package daemon

import (
	"context"
	"encoding/json"
	"errors"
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

	replacementGeneration := w.replacementGeneration.Load()
	loop, release := w.acquireSessionLoop()
	defer release()
	var store *SessionFile
	var generation string
	var entries []types.FileEntry
	changed := false
	err = loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil {
			return fmt.Errorf("Session is still initializing")
		}
		if w.replacement.Load() != nil || w.replacementGeneration.Load() != replacementGeneration {
			return errEngineSessionReplaced
		}
		if err := ContextEditUnavailableError(session.Busy, session.Compacting); err != nil {
			return err
		}
		store = session.Store
		generation = session.Generation
		if store == nil {
			return fmt.Errorf("Session is still initializing")
		}
		current := core.BuildSessionContext(store.BranchFileEntries(), store.ActiveLeafID())
		currentMessages := make([]json.RawMessage, 0, len(current.Messages))
		for _, message := range current.Messages {
			encoded, err := json.Marshal(message)
			if err != nil {
				return fmt.Errorf("Could not encode current context: %w", err)
			}
			currentMessages = append(currentMessages, encoded)
		}
		var err error
		changed, err = applyEditedContext(store, messages, parsed, currentMessages, time.Now(), nil)
		if err != nil || !changed {
			return err
		}
		session.Compacting = true
		entries = store.BranchFileEntries()
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		return nil
	})
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	if !changed {
		return responseSuccess(nil, command, map[string]any{"changed": false})
	}
	engine, ok := w.Engine.(interface {
		rebuildSessionContextIfCurrent([]types.FileEntry, core.GoalBranchReload, func() bool) error
	})
	if !ok {
		err = fmt.Errorf("session engine cannot rebuild context")
	} else {
		current := func() bool {
			snapshot := w.coreSnapshot()
			return w.replacement.Load() == nil && w.replacementGeneration.Load() == replacementGeneration && snapshot.Generation == generation && snapshot.storeSlot == &store.published
		}
		err = engine.rebuildSessionContextIfCurrent(entries, core.GoalBranchReloadSameTimeline, current)
	}
	if clearErr := loop.Do(context.Background(), func(session *SessionCore) error {
		sameSession := session != nil && session.Store == store && session.Generation == generation
		if sameSession {
			session.Compacting = false
			close(w.stateChanged)
			w.stateChanged = make(chan struct{})
		}
		if !sameSession || w.replacementGeneration.Load() != replacementGeneration {
			return fmt.Errorf("Session changed while rebuilding context")
		}
		return nil
	}); clearErr != nil {
		if err != nil {
			err = errors.Join(err, clearErr)
		} else {
			err = clearErr
		}
	}
	if err != nil {
		return responseFailure(nil, command, fmt.Sprintf("Context saved, but the live session could not rebuild it: %v", err), nil)
	}
	return responseSuccess(nil, command, map[string]any{"changed": true})
}
