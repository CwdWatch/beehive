package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type NameScope struct {
	ID                string
	Name              string
	Depth             uint32
	ParentSessionID   *string
	ParentSessionPath *string
}

func NameUnavailableError(name string, depth uint32) string {
	return fmt.Sprintf("Agent name %q is unavailable: an agent of that name already exists at depth %d under this parent", name, depth)
}
func ReservationKey(scope NameScope) string {
	parentType, parentValue := "root", ""
	if scope.Depth != 0 {
		if scope.ParentSessionPath != nil {
			parentType = "path"
			if p, err := filepath.Abs(*scope.ParentSessionPath); err == nil {
				parentValue = filepath.Clean(p)
			} else {
				parentValue = filepath.Clean(*scope.ParentSessionPath)
			}
		} else if scope.ParentSessionID != nil {
			parentType = "id"
			parentValue = *scope.ParentSessionID
		}
	}
	key, _ := json.Marshal([]any{scope.Depth, parentType, parentValue, scope.Name})
	return string(key)
}

// AppendSavedSessionName persists a session_info update and rewrites the JSONL file atomically.
func AppendSavedSessionName(path, name string) error {
	session, err := OpenSessionFile(path)
	if err != nil {
		return err
	}
	session.AppendSessionInfo(name)
	return session.Rewrite()
}

type SavedDeleteResult struct {
	OK     bool   `json:"ok"`
	Method string `json:"method,omitempty"`
	Error  string `json:"error,omitempty"`
}

// DeleteSessionFile tries the platform trash command, then falls back to unlink.
func DeleteSessionFile(path string) SavedDeleteResult {
	return DeleteSessionFileAfterRemoved(path, func(string) {})
}

// DeleteSessionFileAfterRemoved runs its hook after the file is gone but before artifacts are deleted.
func DeleteSessionFileAfterRemoved(path string, afterRemoved func(string)) SavedDeleteResult {
	runErr := exec.Command("trash", "--", path).Run()
	_, statErr := os.Lstat(path)
	removed := errors.Is(statErr, os.ErrNotExist)
	if runErr == nil || removed {
		if afterRemoved != nil {
			afterRemoved(path)
		}
		RemoveSessionArtifacts(path)
		return SavedDeleteResult{OK: true, Method: "trash"}
	}
	if err := os.Remove(path); err != nil {
		return SavedDeleteResult{Error: err.Error()}
	}
	if afterRemoved != nil {
		afterRemoved(path)
	}
	RemoveSessionArtifacts(path)
	return SavedDeleteResult{OK: true, Method: "unlink"}
}

// RemoveSessionArtifacts removes the durable per-session job-artifact partition.
func RemoveSessionArtifacts(sessionPath string) {
	stem := strings.TrimSuffix(filepath.Base(sessionPath), filepath.Ext(sessionPath))
	if stem == "" {
		return
	}
	dir, ok := SessionArtifactDir(sessionPath, stem)
	if ok {
		_ = os.RemoveAll(dir)
	}
}
