package daemon

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Closing publication admission must fence registration independently of the
// early shuttingDown check, which can race with a registration already in flight.
func TestWorkerRegisterCannotPublishAfterAdmissionCloses(t *testing.T) {
	dir := t.TempDir()
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	const workerID, token = "worker", "secret"
	pid := os.Getpid()
	resident := NewResidentWorker(workerID, WorkerDescriptor{
		WorkerID: workerID, PID: uint64(pid), SocketPath: "/old.sock", AuthenticationToken: token,
	}, "")
	supervisor.registry.Insert(resident)
	before := resident.DescriptorSnapshot()
	supervisor.launchDrain.closeAndWait()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	response := supervisor.HandleWorkerRegister(ctx, "request", "worker_register", WorkerRegistration{
		ActiveSessionID: workerID, SocketPath: "/new.sock", PID: pid,
	}, token)
	if response.Success || response.Error == nil || *response.Error != "Supervisor is shutting down" {
		t.Fatalf("registration was not refused: %+v", response)
	}
	if after := resident.DescriptorSnapshot(); !reflect.DeepEqual(after, before) {
		t.Fatalf("registration modified resident after admission closed: before=%+v after=%+v", before, after)
	}
	supervisor.registry.mu.Lock()
	_, recorded := supervisor.registry.registrations[workerID]
	supervisor.registry.mu.Unlock()
	if recorded {
		t.Fatal("registration was recorded after admission closed")
	}
}
