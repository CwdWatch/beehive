package daemon

import (
	"context"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/db"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTransportClientPersistentShellCommands(t *testing.T) {
	agentDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(agentDir, persistentShellHome), 0o700); err != nil {
		t.Fatal(err)
	}
	shell := persistentShell{ID: "shell-1", PID: ^uint32(0), StartID: "not-running", Command: "echo hi", StartedAt: time.Now().UTC().Format(time.RFC3339Nano), SessionID: "session-1"}
	database, err := db.OpenHome(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO persistent_shells(id,pid,start_id,command,started_at,session_id) VALUES(?,?,?,?,?,?)`, shell.ID, shell.PID, shell.StartID, shell.Command, shell.StartedAt, shell.SessionID); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(persistentShellFile(agentDir, shell.ID, "out"), []byte("one\ntwo\nthree\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Supervisor{options: SupervisorOptions{AgentDir: agentDir}}
	call := func(commandType, payload string) (map[string]json.RawMessage, bool) {
		request := clientCommandContext{
			envelope: ParsedDaemonCommand{ID: "req-1", Type: commandType},
			command:  DaemonCommand{Type: commandType, Payload: json.RawMessage(payload)},
		}
		result, handled := s.executeTransportClientCommand(request)
		if !handled || len(result.Frames) != 1 {
			t.Fatalf("%s result = %+v, handled %v", commandType, result, handled)
		}
		var response map[string]json.RawMessage
		if err := json.Unmarshal(result.Frames[0], &response); err != nil {
			t.Fatalf("decode %s response: %v", commandType, err)
		}
		return response, handled
	}
	list, _ := call("list_persistent_shells", `{}`)
	var listData struct {
		Activities []map[string]any `json:"activities"`
	}
	if err := json.Unmarshal(list["data"], &listData); err != nil {
		t.Fatalf("decode shell list: %v", err)
	}
	if len(listData.Activities) != 1 || listData.Activities[0]["id"] != shell.ID || listData.Activities[0]["sessionId"] != shell.SessionID {
		t.Fatalf("shell list = %#v", listData.Activities)
	}
	tail, _ := call("tail_persistent_shell", `{"shellId":"shell-1","lines":2}`)
	var tailData struct {
		ShellID string `json:"shellId"`
		Tail    string `json:"tail"`
	}
	if err := json.Unmarshal(tail["data"], &tailData); err != nil {
		t.Fatalf("decode shell tail: %v", err)
	}
	if tailData.ShellID != shell.ID || tailData.Tail != "two\nthree" {
		t.Fatalf("shell tail = %#v", tailData)
	}
	kill, _ := call("kill_persistent_shell", `{"shellId":"shell-1"}`)
	var success bool
	if err := json.Unmarshal(kill["success"], &success); err != nil {
		t.Fatal(err)
	}
	if !success {
		t.Fatalf("kill response = %s", kill["error"])
	}
}

func TestTransportClientTicketErrors(t *testing.T) {
	s := &Supervisor{registry: NewSessionRegistry()}
	call := func(commandType, payload string) string {
		request := clientCommandContext{
			envelope: ParsedDaemonCommand{ID: "req-ticket", Type: commandType},
			command:  DaemonCommand{Type: commandType, Payload: json.RawMessage(payload)},
			ctx:      context.Background(),
		}
		result, handled := s.executeTransportClientCommand(request)
		if !handled || len(result.Frames) != 1 {
			t.Fatalf("%s handled=%v result=%+v", commandType, handled, result)
		}
		var response struct {
			Success bool   `json:"success"`
			Error   string `json:"error"`
		}
		if err := json.Unmarshal(result.Frames[0], &response); err != nil {
			t.Fatalf("decode %s: %v", commandType, err)
		}
		if response.Success {
			t.Fatalf("%s unexpectedly succeeded", commandType)
		}
		return response.Error
	}
	if got := call("get_direct_worker_transport", `{"activeSessionId":"missing"}`); got != "Unknown active session: missing" {
		t.Fatalf("direct ticket error = %q", got)
	}
	worker := NewResidentWorker("same", WorkerDescriptor{WorkerID: "same", AuthenticationToken: "token"}, "")
	s.registry.Insert(worker)
	if got := call("get_worker_peer_transport", `{"workerToken":"bad","targetActiveSessionId":"same"}`); got != "Worker authentication failed" {
		t.Fatalf("peer auth error = %q", got)
	}
	if got := call("get_worker_peer_transport", `{"workerToken":"token","targetActiveSessionId":"same"}`); got != "Agent messaging cannot target the sending session" {
		t.Fatalf("peer self-target error = %q", got)
	}
}

func TestTransportClientProviderStatusCommand(t *testing.T) {
	s := &Supervisor{options: SupervisorOptions{AgentDir: t.TempDir()}}
	request := clientCommandContext{
		envelope: ParsedDaemonCommand{ID: "provider-status", Type: "get_provider_status"},
		command:  DaemonCommand{Type: "get_provider_status", Payload: json.RawMessage(`{}`)},
		ctx:      context.Background(),
	}
	result, handled := s.executeTransportClientCommand(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("provider status result = %+v, handled %v", result, handled)
	}
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Providers []json.RawMessage `json:"providers"`
		} `json:"data"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatalf("decode provider status response: %v", err)
	}
	if !response.Success || response.Data.Providers == nil || len(response.Data.Providers) != 0 {
		t.Fatalf("provider status response = %+v, want successful empty providers list", response)
	}
}

func TestDaemonClientRoutesWorkerIdlePassivation(t *testing.T) {
	supervisor := &Supervisor{registry: NewSessionRegistry()}
	request := clientCommandContext{
		ctx:      context.Background(),
		envelope: ParsedDaemonCommand{ID: "idle-1", Type: "worker_idle_passivation", Command: json.RawMessage(`{"workerToken":"missing"}`)},
		command:  DaemonCommand{Type: "worker_idle_passivation", Payload: json.RawMessage(`{"workerToken":"missing"}`)},
	}
	result, handled := supervisor.executeDaemonClientCommand(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("worker idle passivation handled=%v result=%+v", handled, result)
	}
	var response struct {
		Command string `json:"command"`
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if response.Command != "worker_idle_passivation" || response.Success || response.Error != "Worker authentication failed" {
		t.Fatalf("worker idle passivation response = %+v", response)
	}
}
