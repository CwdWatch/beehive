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
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.Store = session
		core.Created = true
	})
	store := &workerCronJobStore{AgentCronJobStore: core.NewSessionArtifactCronJobStore()}
	hooks := NewQueueHooks(w)
	w.scheduled = &workerScheduledJobs{store: store, hooks: hooks, jobs: NewScheduledJobs(store, hooks)}
	release := w.holdSessionLoopForTest(t)
	defer release()
	done := make(chan map[string]any, 1)
	go func() { done <- w.handleHeartbeatsList() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		release()
		<-done
		t.Fatal("heartbeats_list waited for session loop")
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
