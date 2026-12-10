package daemon

import (
	"context"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/core"
	"testing"
)

func writeWorkerSavedSession(t *testing.T, path, name string) *SessionFile {
	t.Helper()
	id := core.SessionIDFromRef(path)
	header, err := json.Marshal(map[string]any{
		"type": "session", "id": id, "timestamp": "2026-01-01T00:00:00Z", "cwd": t.TempDir(), "sessionName": name,
	})
	if err != nil {
		t.Fatal(err)
	}
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Create(context.Background(), id, string(header)); err != nil {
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
	worker.Core.Store = current
	setCreatedForTest(worker)
	return worker
}

func TestWorkerRenameSavedSessionDispatchesOwnAndSavedFiles(t *testing.T) {
	agentDir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", agentDir)
	activePath := "active"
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

	savedPath := "saved"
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
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", agentDir)
	activePath := "active"
	active := writeWorkerSavedSession(t, activePath, "active")
	worker := workerForSavedSessionCommands(agentDir, active)

	activeResponse := worker.DispatchCommand(context.Background(), "delete_saved_session", savedSessionCommandInput(t, map[string]string{"sessionPath": activePath}))
	if activeResponse.Success || activeResponse.Error == nil || *activeResponse.Error != "Cannot delete the currently active session" {
		t.Fatalf("delete active session = %#v", activeResponse)
	}
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := transcripts.Header(context.Background(), "active"); err != nil {
		t.Fatalf("active transcript was removed: %v", err)
	}

	savedPath := "saved"
	writeWorkerSavedSession(t, savedPath, "saved")
	t.Setenv("PATH", t.TempDir())
	savedResponse := worker.DispatchCommand(context.Background(), "delete_saved_session", savedSessionCommandInput(t, map[string]string{"sessionPath": savedPath}))
	result, ok := savedResponse.Data.(SavedDeleteResult)
	if !savedResponse.Success || !ok || !result.OK {
		t.Fatalf("delete saved session = %#v", savedResponse)
	}
	if _, err := transcripts.Header(context.Background(), "saved"); err != core.ErrNoTranscript {
		t.Fatalf("saved transcript still exists: %v", err)
	}
	missing := DeleteSessionFile(savedPath)
	if missing.OK || missing.Error != "remove saved: no such file or directory" {
		t.Fatalf("delete missing session = %#v", missing)
	}
}
