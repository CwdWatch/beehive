package daemon

import (
	"context"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDaemonShutdownPreservesIdleSessionDescriptor(t *testing.T) {
	dir := testDescriptorDir(t)
	path := filepath.Join(dir, "worker.json")
	stopAt, archive := "2026-12-04T00:00:00Z", false
	worker := NewResidentWorker("worker", WorkerDescriptor{SessionFile: filepath.Join(dir, "session.jsonl"), StopRequestedAt: &stopAt, ArchiveOnStop: &archive}, path)
	if err := PersistWorker(path, worker.DescriptorSnapshot()); err != nil {
		t.Fatal(err)
	}
	supervisor := &Supervisor{log: NewRotatingLog(filepath.Join(dir, "daemon.log"))}
	if supervisor.retireWorkerAfterStopWithProof(t.Context(), worker, preserveInterruptedStop, func(_ context.Context, _ *ResidentWorker) bool { return true }) {
		t.Fatal("idle saved session descriptor retired")
	}
	raw, err := workerdescriptors.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	var d WorkerDescriptor
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	if d.StopRequestedAt != nil || d.ArchiveOnStop != nil {
		t.Fatal("shutdown tombstone prevents adoption")
	}
}

func TestActiveGoalSurvivesLongDaemonDowntime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := "{\"type\":\"session\",\"version\":3,\"id\":\"s\",\"timestamp\":\"2026-01-01T00:00:00.000Z\",\"cwd\":\"/tmp\"}\n" +
		"{\"type\":\"custom\",\"id\":\"g1\",\"timestamp\":\"2026-01-01T00:00:01.000Z\",\"customType\":\"thread_goal_state\",\"data\":{\"active\":true,\"status\":\"active\",\"goalId\":\"id\",\"objective\":\"objective\",\"tokensUsed\":0,\"timeUsedSeconds\":0,\"continuationsUsed\":0}}\n"
	if err := os.WriteFile(path, []byte(rows), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if !activeGoalPersisted(path) {
		t.Fatal("active goal lost after daemon downtime")
	}
}
