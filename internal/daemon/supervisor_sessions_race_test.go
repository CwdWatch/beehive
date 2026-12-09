package daemon

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestHandleListConcurrentDescriptorUpdate(t *testing.T) {
	dir := t.TempDir()
	sessions := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sessions, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sessions, "session.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"session","id":"one","timestamp":"2026-01-01T00:00:00Z","cwd":"/"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "sock")})
	if err != nil {
		t.Fatal(err)
	}
	resident := NewResidentWorker("one", WorkerDescriptor{SessionFile: path}, "")
	s.registry.Insert(resident)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			if err := resident.UpdateDescriptor(func(d *WorkerDescriptor) error { d.ConsecutiveFailures++; return nil }, func(string, WorkerDescriptor) error { return nil }); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		all := true
		for i := 0; i < 100; i++ {
			result := s.HandleList(context.Background(), "id", "list", &all, nil, &sessions)
			if !result.Success {
				t.Errorf("list: %v", result.Error)
				return
			}
		}
	}()
	wg.Wait()
}
