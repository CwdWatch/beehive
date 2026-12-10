package daemon

import (
	"context"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"os"
	"path/filepath"
	"testing"
)

func TestBootAdoptionFailuresRejectClient(t *testing.T) {
	for _, scenario := range []string{"invalid descriptor", "failed adoption", "live worker unreachable"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			socket := filepath.Join(dir, "supervisor.sock")
			s, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: socket})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(s.descriptorDir, "worker.json")
			if scenario == "invalid descriptor" {
				if err := workerdescriptors.Write(path, []byte("{")); err != nil {
					t.Fatal(err)
				}
			} else {
				d := WorkerDescriptor{Version: 2, WorkerID: "worker", PID: uint64(os.Getpid()), SocketPath: filepath.Join(dir, "worker.sock"), RecoveryJournalPath: filepath.Join(dir, "recovery.jsonl"), SupervisorSocketPath: socket, AuthenticationToken: "token", RootActiveSessionID: "worker", Lifecycle: "ready"}
				if err := PersistWorker(path, d); err != nil {
					t.Fatal(err)
				}
				if scenario == "failed adoption" {
					s.launchDrain.closeAndWait()
				}
			}
			s.adoptionDone = make(chan struct{})
			s.adoptionErr = s.AdoptPersistedWorkers(context.Background())
			if s.adoptionErr == nil {
				t.Fatal("boot accepted an unresolved worker")
			}
			close(s.adoptionDone)
			conn := &clientConnection{id: "boot-test", pause: &ClientConnectionState{}}
			result := s.DispatchClientCommand(context.Background(), conn, `{"type":"command","id":"list","protocol":{"name":"beehive.daemon","version":7},"command":{"type":"list"}}`)
			var response struct {
				Success bool `json:"success"`
			}
			if len(result.Frames) != 1 || json.Unmarshal(result.Frames[0], &response) != nil || !response.Success {
				t.Fatalf("list was blocked by adoption failure: %s", result.Frames)
			}
		})
	}
}
