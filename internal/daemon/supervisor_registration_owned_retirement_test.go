package daemon

import (
	"context"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"os"
	"path/filepath"
	"testing"
)

type registeredCompletedChild struct {
	pid  uint32
	done chan struct{}
}

func (c *registeredCompletedChild) ID() uint32            { return c.pid }
func (c *registeredCompletedChild) Kill() error           { return nil }
func (c *registeredCompletedChild) Done() <-chan struct{} { return c.done }
func (c *registeredCompletedChild) Wait() error           { return nil }

func TestOwnedRetirementAfterRegistrationObservesStartID(t *testing.T) {
	dir := t.TempDir()
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: dir, SocketPath: filepath.Join(dir, "daemon.sock")})
	if err != nil {
		t.Fatal(err)
	}
	const workerID, token, instance = "worker", "secret", "generation-one"
	instanceValue := instance
	pid := uint32(os.Getpid())
	if GetProcessStartID(pid) == nil {
		t.Skip("process start ID unavailable on this platform")
	}
	path := filepath.Join(supervisor.descriptorDir, "worker.json")
	descriptor := WorkerDescriptor{WorkerID: workerID, PID: uint64(pid), AuthenticationToken: token, WorkerInstanceID: &instanceValue}
	worker := NewResidentWorker(workerID, descriptor, path)
	supervisor.registry.Insert(worker)
	child := &registeredCompletedChild{pid: pid, done: make(chan struct{})}
	if err := supervisor.PublishSpawnedWorkerDescriptor(t.Context(), worker, workerProcessDescriptor(descriptor), WorkerSpawnUnsynced, &SpawnedWorker{Child: child}); err != nil {
		t.Fatal(err)
	}
	response := supervisor.HandleWorkerRegister(t.Context(), "request", "worker_register", WorkerRegistration{ActiveSessionID: workerID, PID: int(pid), SocketPath: filepath.Join(dir, "worker.sock"), WorkerInstanceID: &instanceValue}, token)
	if !response.Success {
		t.Fatalf("registration failed: %+v", response)
	}
	if worker.DescriptorSnapshot().ProcessStartID == nil {
		t.Fatal("registration did not observe process start ID")
	}
	close(child.done)
	if !supervisor.retireWorkerAfterStopWithProof(t.Context(), worker, retireGracefulStop, func(context.Context, *ResidentWorker) bool { return true }) {
		t.Fatal("retirement refused after matching registration and completed child")
	}
	if _, err := workerdescriptors.Read(path); !os.IsNotExist(err) {
		t.Fatalf("descriptor remains after retirement: %v", err)
	}
}
