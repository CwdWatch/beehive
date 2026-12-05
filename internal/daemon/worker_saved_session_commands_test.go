package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeWorkerSavedSession(t *testing.T, path, name string) *SessionFile {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	header, err := json.Marshal(map[string]any{
		"type": "session", "id": filepath.Base(path), "timestamp": "2026-01-01T00:00:00Z", "cwd": t.TempDir(), "sessionName": name,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(header, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func savedSessionCommandInput(t *testing.T, fields map[string]string) json.RawMessage {
	t.Helper()
	payload, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func workerForSavedSessionCommands(agentDir string, current *SessionFile) *Worker {
	worker := NewWorker(WorkerConfig{AgentDir: agentDir, ActiveSessionID: "active"}, nil)
	worker.Core.Created = true
	worker.Core.Store = current
	return worker
}

func TestWorkerRenameSavedSessionDispatchesOwnAndSavedFiles(t *testing.T) {
	agentDir := t.TempDir()
	activePath := filepath.Join(agentDir, "sessions", "active.jsonl")
	active := writeWorkerSavedSession(t, activePath, "before")
	worker := workerForSavedSessionCommands(agentDir, active)

	response := worker.DispatchCommand(context.Background(), "rename_saved_session", savedSessionCommandInput(t, map[string]string{"sessionPath": activePath, "name": " renamed "}))
	if !response.Success || response.Data != nil {
		t.Fatalf("rename active saved session = %#v", response)
	}
	info, ok := ReadSessionInfo(activePath)
	if !ok || info.Name == nil || *info.Name != "renamed" {
		t.Fatalf("active session info after rename = %#v, found %v", info, ok)
	}

	savedPath := filepath.Join(agentDir, "sessions", "saved.jsonl")
	writeWorkerSavedSession(t, savedPath, "before")
	response = worker.DispatchCommand(context.Background(), "rename_saved_session", savedSessionCommandInput(t, map[string]string{"sessionPath": savedPath, "name": "saved rename"}))
	if !response.Success || response.Data != nil {
		t.Fatalf("rename other saved session = %#v", response)
	}
	info, ok = ReadSessionInfo(savedPath)
	if !ok || info.Name == nil || *info.Name != "saved rename" {
		t.Fatalf("saved session info after rename = %#v, found %v", info, ok)
	}
}

func TestWorkerDeleteSavedSessionProtectsActiveAndDeletesSavedFile(t *testing.T) {
	agentDir := t.TempDir()
	activePath := filepath.Join(agentDir, "sessions", "active.jsonl")
	active := writeWorkerSavedSession(t, activePath, "active")
	worker := workerForSavedSessionCommands(agentDir, active)

	activeResponse := worker.DispatchCommand(context.Background(), "delete_saved_session", savedSessionCommandInput(t, map[string]string{"sessionPath": activePath}))
	if activeResponse.Success || activeResponse.Error == nil || *activeResponse.Error != "Cannot delete the currently active session" {
		t.Fatalf("delete active session = %#v", activeResponse)
	}
	if _, err := os.Stat(activePath); err != nil {
		t.Fatalf("active file was removed: %v", err)
	}

	savedPath := filepath.Join(agentDir, "sessions", "saved.jsonl")
	writeWorkerSavedSession(t, savedPath, "saved")
	t.Setenv("PATH", t.TempDir())
	savedResponse := worker.DispatchCommand(context.Background(), "delete_saved_session", savedSessionCommandInput(t, map[string]string{"sessionPath": savedPath}))
	result, ok := savedResponse.Data.(SavedDeleteResult)
	if !savedResponse.Success || !ok || !result.OK {
		t.Fatalf("delete saved session = %#v", savedResponse)
	}
	if _, err := os.Stat(savedPath); !os.IsNotExist(err) {
		t.Fatalf("saved file still exists or stat failed unexpectedly: %v", err)
	}
}
