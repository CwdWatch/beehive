package daemon

import (
	"path/filepath"

	"github.com/csmoke66/beehive/internal/core"
)

// SessionArtifactDir returns the durable scheduled-job partition for a session file.
// The partition is a sibling of the sessions directory, keyed by session ID.
func SessionArtifactDir(sessionFile, sessionID string) (string, bool) {
	parent := filepath.Dir(sessionFile)
	if parent == "." || parent == sessionFile {
		return "", false
	}
	root := filepath.Dir(parent)
	if root == "." || root == parent {
		return "", false
	}
	return filepath.Join(root, "session-artifacts", sessionID), true
}

// RegisterSessionJobArtifact connects a persisted session to its isolated job catalog.
// In-memory sessions have no session file and therefore no durable artifact partition.
func RegisterSessionJobArtifact(store *core.AgentCronJobStore, sessionFile, sessionID string) bool {
	if store == nil || sessionFile == "" || sessionID == "" {
		return false
	}
	dir, ok := SessionArtifactDir(sessionFile, sessionID)
	if !ok {
		return false
	}
	return store.RegisterSessionArtifact(sessionID, dir)
}

// SessionJobBinding records the live worker identity used when reattaching scheduled jobs.
type SessionJobBinding struct {
	ActiveSessionID string
	SessionID       string
	SessionFile     string
	Cwd             string
}

// BindSessionJobArtifact registers the artifact partition and returns the identity tuple used
// by the store's rebind operation. A false result means the session is not persisted.
func BindSessionJobArtifact(store *core.AgentCronJobStore, binding SessionJobBinding) (core.SessionBinding, bool) {
	if binding.SessionFile == "" || binding.SessionID == "" {
		return core.SessionBinding{}, false
	}
	RegisterSessionJobArtifact(store, binding.SessionFile, binding.SessionID)
	return core.SessionBinding{
		ActiveSessionID: binding.ActiveSessionID,
		SessionID:       binding.SessionID,
		SessionFile:     binding.SessionFile,
		Cwd:             binding.Cwd,
	}, true
}
