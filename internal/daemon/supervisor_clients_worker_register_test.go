package daemon

import (
	"context"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestWorkerRegisterReturnsTerminalRefusalForMissingOrStoppingWorker(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "daemon.sock")
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: socket})
	if err != nil {
		t.Fatal(err)
	}
	// Use an unoccupied positive PID so the tombstone path has no process to stop.
	const pid = 1 << 30
	if alive, err := IsProcessAlive(pid); alive || err != nil {
		t.Skipf("fixture PID is not known to be dead: alive=%t, error=%v", alive, err)
	}
	stopAt := NowISO()
	const token = "worker-secret"
	for _, id := range []string{"missing", "stopping"} {
		t.Run(id, func(t *testing.T) {
			workerSocket := filepath.Join(dir, id+".sock")
			if id == "stopping" {
				descriptor := WorkerDescriptor{
					Version: 2, WorkerID: id, RootActiveSessionID: id, PID: pid,
					SupervisorSocketPath: socket, SocketPath: workerSocket,
					AuthenticationToken: token, Lifecycle: "ready", StopRequestedAt: &stopAt,
				}
				path := filepath.Join(supervisor.descriptorDir, id+".json")
				if err := PersistWorker(path, descriptor); err != nil {
					t.Fatal(err)
				}
				raw, err := workerdescriptors.Read(path)
				if err != nil {
					t.Fatal(err)
				}
				loaded, err := decodeWorkerDescriptor(raw)
				if err != nil || loaded.Lifecycle != "ready" || loaded.StopRequestedAt == nil || *loaded.StopRequestedAt != stopAt {
					t.Fatalf("invalid persisted stop fixture: descriptor=%+v error=%v", loaded, err)
				}
			}
			response := supervisor.HandleWorkerRegister(t.Context(), "register", "worker_register", WorkerRegistration{
				ActiveSessionID: id, SocketPath: workerSocket, PID: pid,
			}, token)
			want := UnknownSessionWorkerPrefix + ": " + id
			if id == "stopping" {
				want = TombstonedRegistrationRefusal(id)
			}
			if response.Success || response.Error == nil || *response.Error != want || !isDefinitiveRegistrationRejection(*response.Error) {
				t.Fatalf("expected terminal refusal %q, got %+v", want, response)
			}
		})
	}
}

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

func TestWorkerRegisterPublishesReplacementBeforeRosterPullFinishes(t *testing.T) {
	dir := t.TempDir()
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	const workerID, token, socketPath = "worker-1", "secret", "/worker.sock"
	pid := os.Getpid()
	resident := NewResidentWorker(workerID, WorkerDescriptor{
		WorkerID: workerID, PID: uint64(pid), SocketPath: socketPath, AuthenticationToken: token,
	}, "")
	queue := newWorkerRequestQueue(2)
	resident.commandChannel = queue
	supervisor.registry.Insert(resident)
	ctx, cancel := context.WithCancel(context.Background())
	var registrations sync.WaitGroup
	defer registrations.Wait()
	defer cancel()
	results := make(chan DaemonResponse, 2)
	register := func(instance string) {
		registrations.Go(func() {
			results <- supervisor.HandleWorkerRegister(ctx, instance, "worker_register", WorkerRegistration{
				ActiveSessionID: workerID, SocketPath: socketPath, PID: pid, WorkerInstanceID: &instance,
			}, token)
		})
	}
	readCtx, cancelRead := context.WithTimeout(ctx, time.Second)
	defer cancelRead()
	register("old")
	first, err := queue.receive(readCtx)
	if err != nil || first.CommandType != "get_state" {
		t.Fatalf("first roster pull: %+v, %v", first, err)
	}
	register("new")
	second, err := queue.receive(readCtx)
	if err != nil || second.CommandType != "get_state" {
		t.Fatalf("replacement did not reach its roster pull while the predecessor was pending: %+v, %v", second, err)
	}
	supervisor.rosterMu.Lock()
	generation := supervisor.roster.watermarks[workerID].instance
	supervisor.rosterMu.Unlock()
	if descriptor := resident.DescriptorSnapshot(); descriptor.WorkerInstanceID == nil || *descriptor.WorkerInstanceID != "new" || generation != "new" {
		t.Fatalf("replacement identity and roster disagree: descriptor=%v roster=%s", descriptor.WorkerInstanceID, generation)
	}
	for _, request := range []WorkerRequest{first, second} {
		resident.ResolvePending(request.RequestID, WorkerReply{Typed: &DaemonResponse{Type: "get_state"}})
		if reply := <-results; !reply.Success {
			t.Fatalf("registration failed: %+v", reply)
		}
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

func TestWorkerRegisterRejectsResidentWithPublishedStopIntent(t *testing.T) {
	dir := t.TempDir()
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	stopAt := NowISO()
	resident := NewResidentWorker("worker-1", WorkerDescriptor{
		WorkerID: "worker-1", PID: uint64(os.Getpid()), SocketPath: "/worker.sock",
		AuthenticationToken: "secret", StopRequestedAt: &stopAt, Lifecycle: "ready",
	}, "")
	supervisor.registry.Insert(resident)
	before := resident.DescriptorSnapshot()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	response := supervisor.HandleWorkerRegister(ctx, "register", "worker_register", WorkerRegistration{
		ActiveSessionID: "worker-1", SocketPath: "/replacement.sock", PID: os.Getpid(),
	}, "secret")
	if response.Success || response.Error == nil || !isDefinitiveRegistrationRejection(*response.Error) {
		t.Fatalf("expected terminal refusal, got %+v", response)
	}
	after := resident.DescriptorSnapshot()
	if after.SocketPath != before.SocketPath || after.Lifecycle != before.Lifecycle {
		t.Fatalf("registration changed stopping descriptor: before=%+v after=%+v", before, after)
	}
}
