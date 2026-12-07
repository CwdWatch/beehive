package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestSwitchSessionRejectsEmptyCWDOverrideBeforeTeardown(t *testing.T) {
	dir := t.TempDir()
	target := NewSessionFile(dir, nil, 0)
	target.Path = filepath.Join(dir, "target.jsonl")
	if err := target.Rewrite(); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{AgentDir: dir}, &ScriptedEngine{})
	current := NewSessionFile(dir, nil, 0)
	worker.Core.Created, worker.Core.Store, worker.Core.CWD = true, current, dir
	payload, err := json.Marshal(map[string]string{"sessionPath": target.Path, "cwdOverride": ""})
	if err != nil {
		t.Fatal(err)
	}
	reply := worker.HandleSwitchSession(context.Background(), payload)
	if reply.Success || reply.ErrorInfo == nil || reply.ErrorInfo.Code != "missing_session_cwd" {
		t.Fatalf("response = %s", marshalDaemonResponse(reply))
	}
	if worker.Core.Store != current || worker.Core.CWD != dir {
		t.Fatal("failed preparation changed the active session")
	}
}
