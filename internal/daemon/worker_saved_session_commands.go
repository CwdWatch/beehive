package daemon

import (
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"strings"
)

func savedSessionCommandPayload(payload json.RawMessage) (map[string]any, error) {
	var value any
	if err := json.Unmarshal(payload, &value); err != nil {
		return nil, err
	}
	object, _ := value.(map[string]any)
	return object, nil
}

// HandleRenameSavedSession renames this worker's session or a saved session file.
func (w *Worker) HandleRenameSavedSession(payload json.RawMessage) DaemonResponse {
	const command = "rename_saved_session"
	fail := func(message string) DaemonResponse { return responseFailure(nil, command, message, nil) }
	if err := w.requireCreated(command); err != nil {
		return fail(err.Error())
	}
	input, err := savedSessionCommandPayload(payload)
	if err != nil {
		return fail("Invalid session name")
	}
	name, _ := input["name"].(string)
	name = strings.TrimSpace(name)
	if name == "" {
		return fail("Session name cannot be empty")
	}
	sessionPath, _ := input["sessionPath"].(string)
	session := w.sessionSnapshot()
	if session.Store != nil && session.Store.Path != "" && CanonicalSessionPath(session.Store.Path) == CanonicalSessionPath(sessionPath) {
		commandPayload, _ := json.Marshal(map[string]string{"name": name})
		response := w.HandleRename(command, commandPayload)
		response.Data = nil
		return response
	}
	if _, ok := ReadSessionInfo(sessionPath); !ok {
		return fail(fmt.Sprintf("Session not found: %s", sessionPath))
	}
	if err := AppendSavedSessionName(sessionPath, name); err != nil {
		return fail(err.Error())
	}
	return responseSuccess(nil, command, nil)
}

// HandleDeleteSavedSession refuses this worker's active file and deletes another saved file.
func (w *Worker) HandleDeleteSavedSession(payload json.RawMessage) DaemonResponse {
	const command = "delete_saved_session"
	fail := func(message string) DaemonResponse { return responseFailure(nil, command, message, nil) }
	if err := w.requireCreated(command); err != nil {
		return fail(err.Error())
	}
	input, err := savedSessionCommandPayload(payload)
	if err != nil {
		return fail("invalid delete_saved_session payload")
	}
	sessionPath, _ := input["sessionPath"].(string)
	session := w.sessionSnapshot()
	if session.Store != nil && session.Store.Path != "" && CanonicalSessionPath(session.Store.Path) == CanonicalSessionPath(sessionPath) {
		return fail("Cannot delete the currently active session")
	}
	sessionsDir, err := SessionsDir(w.Config.AgentDir)
	if err != nil {
		sessionsDir = filepath.Join(w.Config.AgentDir, "sessions")
	}
	capture := captureSavedSessionDelete(sessionPath, nil)
	result := DeleteSessionFileAfterRemoved(sessionPath, func(deleted string) {
		if w.scheduled != nil && w.scheduled.jobs != nil {
			w.scheduled.jobs.CancelDeletedSessionJobs(deleted)
		}
	})
	if result.OK {
		if capture.child {
			ledger := NewRLMChildLedger(w.Config.AgentDir, sessionsDir)
			if _, err := tombstoneSavedSessionDeleteCaptured(ledger, capture); err != nil {
				log.Printf("failed to append RLM ledger delete tombstone: %v", err)
			}
		}
		if w.scheduled != nil {
			w.scheduled.Wake()
		}
	}
	return responseSuccess(nil, command, result)
}
