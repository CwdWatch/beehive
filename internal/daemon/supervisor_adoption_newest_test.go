package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenSessionAdoptsNewestDescriptor(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "supervisor.sock")
	s, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: socket})
	if err != nil {
		t.Fatal(err)
	}
	session := filepath.Join(dir, "session.jsonl")
	for _, id := range []string{"a-older", "z-newer"} {
		path := filepath.Join(s.descriptorDir, id+".json")
		d := WorkerDescriptor{Version: 2, WorkerID: id, PID: uint64(os.Getpid()), SocketPath: filepath.Join(dir, id+".sock"), SupervisorSocketPath: socket, AuthenticationToken: "token", RootActiveSessionID: id, Lifecycle: "ready", SessionFile: session}
		if err := PersistWorker(path, d); err != nil {
			t.Fatal(err)
		}
		s.registry.Insert(NewResidentWorker(id, d, path))
	}
	got, err := s.adoptDescriptorForSessionFile(context.Background(), session)
	if err != nil || got != "z-newer" {
		t.Fatalf("adopted %q, err %v; want newer", got, err)
	}
}
