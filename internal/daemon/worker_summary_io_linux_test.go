package daemon

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestSummaryStoreReadDoesNotHoldWorkerLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.fifo")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	store := NewSessionFile("/work", nil, 0)
	store.Path = path
	store.publishStoreState()
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	w.mutateCoreForTest(t, func(c *SessionCore) { c.Store = store })
	sessionInfoCache.Lock()
	done := make(chan struct{})
	go func() { _, _ = w.publishedSessionSummary(); close(done) }()
	opened := make(chan *os.File, 1)
	go func() { f, _ := os.OpenFile(path, os.O_WRONLY, 0); opened <- f }()
	var writer *os.File
	select {
	case writer = <-opened:
		if writer == nil {
			sessionInfoCache.Unlock()
			t.Fatal("open fifo writer")
		}
	case <-time.After(5 * time.Second):
		sessionInfoCache.Unlock()
		t.Fatal("summary did not open store")
	}
	acquired := make(chan struct{})
	go func() { w.mutateCoreForTest(t, func(*SessionCore) {}); close(acquired) }()
	blocked := false
	select {
	case <-acquired:
	case <-time.After(5 * time.Second):
		blocked = true
	}
	sessionInfoCache.Unlock()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
	if blocked {
		<-acquired
		t.Fatal("summary store read blocked session loop")
	}
}
