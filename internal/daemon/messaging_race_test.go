package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
)

func TestWakeSavedTargetConcurrentDescriptorUpdate(t *testing.T) {
	dir := t.TempDir()
	s, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "sock")})
	if err != nil {
		t.Fatal(err)
	}
	source := NewResidentWorker("source", WorkerDescriptor{SessionDir: dir}, "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			if err := source.UpdateDescriptor(func(d *WorkerDescriptor) error { d.ConsecutiveFailures++; return nil }, func(string, WorkerDescriptor) error { return nil }); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			s.wakeSavedTarget(ctx, errors.New(unknownActiveSessionPrefix), "missing", source, nil)
		}
	}()
	wg.Wait()
}
