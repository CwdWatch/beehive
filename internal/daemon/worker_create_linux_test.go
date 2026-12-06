package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestWorkerCreateRejectsFIFOWithoutWaitingForWriter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]string{"cwd": dir, "sessionPath": path})
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{AgentDir: dir, ActiveSessionID: "reopen"}, reopenFixtureEngine{})
	reply := make(chan DaemonResponse, 1)
	go func() { reply <- worker.HandleCreate(context.Background(), payload) }()
	select {
	case got := <-reply:
		if got.Success || got.Error == nil || *got.Error != "Saved session path is not a regular file: "+path {
			t.Fatalf("create reply = %+v (%s)", got, responseError(got))
		}
		lease, err := AcquireRuntimeSessionLease(path, dir)
		if err != nil {
			t.Fatalf("refused create retained its lease: %v", err)
		}
		lease.Release()
	case <-time.After(3 * time.Second):
		t.Fatal("worker create did not return without a FIFO writer")
	}
}
