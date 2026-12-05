package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerRegisterUsesRustTokenField(t *testing.T) {
	agentDir := t.TempDir()
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: agentDir, SocketPath: filepath.Join(agentDir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}

	activeSessionID := "worker-1"
	token := "worker-secret"
	instanceID := "instance-1"
	pid := os.Getpid()
	resident := NewResidentWorker(activeSessionID, WorkerDescriptor{
		WorkerID:            activeSessionID,
		PID:                 uint64(pid),
		SocketPath:          "/worker.sock",
		AuthenticationToken: token,
		WorkerInstanceID:    &instanceID,
	}, "")
	supervisor.registry.Insert(resident)

	command, err := json.Marshal(map[string]any{
		"activeSessionId":  activeSessionID,
		"socketPath":       "/worker.sock",
		"workerInstanceId": instanceID,
		"token":            token,
		"pid":              pid,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request := clientCommandContext{
		ctx:      ctx,
		envelope: ParsedDaemonCommand{ID: "register-1", Type: "worker_register", Command: command},
		command:  DaemonCommand{Type: "worker_register", Payload: command},
	}
	result, handled := supervisor.executeDaemonClientCommand(request)
	if !handled || len(result.Frames) != 1 {
		t.Fatalf("worker register result = %+v, handled = %t", result, handled)
	}
	var response struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(result.Frames[0], &response); err != nil {
		t.Fatal(err)
	}
	if !response.Success {
		t.Fatalf("worker register failed with Rust token field: %s", response.Error)
	}
}

func TestWorkerRegisterRetainsUnobservableProcessStartID(t *testing.T) {
	agentDir := t.TempDir()
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: agentDir, SocketPath: filepath.Join(agentDir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	const pid = 1<<32 - 1
	startID := "previous-start-id"
	resident := NewResidentWorker("worker-1", WorkerDescriptor{
		WorkerID: "worker-1", PID: pid, SocketPath: "/worker.sock",
		AuthenticationToken: "secret", ProcessStartID: &startID,
	}, "")
	supervisor.registry.Insert(resident)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	response := supervisor.HandleWorkerRegister(ctx, "register-1", "worker_register", WorkerRegistration{
		ActiveSessionID: "worker-1", SocketPath: "/worker.sock", PID: pid,
	}, "secret")
	if !response.Success {
		t.Fatalf("registration failed: %+v", response)
	}
	got := resident.DescriptorSnapshot().ProcessStartID
	if got == nil || *got != startID {
		t.Fatalf("process start ID = %v, want %q", got, startID)
	}
}
