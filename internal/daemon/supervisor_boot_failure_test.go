package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
				if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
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
			result := s.DispatchClientCommand(context.Background(), conn, `{"type":"command","id":"create","protocol":{"name":"beehive.daemon","version":7},"command":{"type":"create","sessionPath":"/tmp/saved.jsonl"}}`)
			var response struct {
				Success bool   `json:"success"`
				Error   string `json:"error"`
			}
			if len(result.Frames) != 1 || json.Unmarshal(result.Frames[0], &response) != nil || response.Success || !strings.Contains(response.Error, "worker adoption failed") {
				t.Fatalf("client did not receive adoption failure: %s", result.Frames)
			}
		})
	}
}
