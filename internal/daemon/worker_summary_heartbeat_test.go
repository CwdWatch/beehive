package daemon

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestHeartbeatListRegistersCurrentSessionArtifact(t *testing.T) {
	dir := t.TempDir()
	session := NewSessionFile(dir, nil, 0)
	session.Path = filepath.Join(dir, "sessions", "session.jsonl")
	session.publishStoreState()
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.lockCore()
	w.Core.Store = session
	w.Core.Created = true
	w.unlockCore()
	store := &workerCronJobStore{AgentCronJobStore: core.NewSessionArtifactCronJobStore()}
	hooks := NewQueueHooks(w)
	w.scheduled = &workerScheduledJobs{store: store, hooks: hooks, jobs: NewScheduledJobs(store, hooks)}
	w.lockCore()
	done := make(chan map[string]any, 1)
	go func() { done <- w.handleHeartbeatsList() }()
	select {
	case <-done:
		w.unlockCore()
	case <-time.After(5 * time.Second):
		w.unlockCore()
		<-done
		t.Fatal("heartbeats_list waited for worker lock")
	}
	want, ok := SessionArtifactDir(session.Path, session.SessionID())
	if !ok {
		t.Fatal("invalid session path")
	}
	want = filepath.Join(want, core.SessionScheduledJobsFilename)
	if got := store.SessionArtifacts()[session.SessionID()]; got != want {
		t.Fatalf("artifact path = %q, want %q", got, want)
	}
}
