package daemon

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
)

func TestParentDeathDescriptorConcurrentUpdate(t *testing.T) {
	dir := t.TempDir()
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	parent := NewResidentWorker("parent", WorkerDescriptor{RootActiveSessionID: "parent"}, "")
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			if err := parent.UpdateDescriptor(func(d *WorkerDescriptor) error { d.ConsecutiveFailures++; return nil }, func(string, WorkerDescriptor) error { return nil }); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			supervisor.closeChildrenOfDeadParent(context.Background(), parent)
		}
	}()
	wg.Wait()
}
