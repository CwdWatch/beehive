package daemon

import (
	"context"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

type syntheticOwnedChild struct {
	done    chan struct{}
	entered chan struct{}
	once    sync.Once
}

func (c *syntheticOwnedChild) ID() uint32  { return 123456789 }
func (c *syntheticOwnedChild) Kill() error { return nil }
func (c *syntheticOwnedChild) Done() <-chan struct{} {
	c.once.Do(func() { close(c.entered) })
	return c.done
}
func (c *syntheticOwnedChild) Wait() error { return nil }

func TestOwnedRetirementWaitsForPublishedChild(t *testing.T) {
	dir := testDescriptorDir(t)
	path := filepath.Join(dir, "worker.json")
	worker := NewResidentWorker("worker", WorkerDescriptor{WorkerID: "worker"}, path)
	supervisor := &Supervisor{log: NewRotatingLog(filepath.Join(dir, "daemon.log")), roster: NewAgentRoster()}
	child := &syntheticOwnedChild{done: make(chan struct{}), entered: make(chan struct{})}
	instance, start := "generation-one", "start-one"
	descriptor := workerProcessDescriptor(worker.DescriptorSnapshot())
	descriptor.PID, descriptor.ProcessStartID, descriptor.WorkerInstanceID = uint64(child.ID()), &start, &instance
	if err := supervisor.PublishSpawnedWorkerDescriptor(t.Context(), worker, descriptor, WorkerSpawnUnsynced, &SpawnedWorker{Child: child}); err != nil {
		t.Fatal(err)
	}
	before, err := workerdescriptors.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan bool, 1)
	go func() {
		result <- supervisor.retireWorkerAfterStopWithProof(ctx, worker, retireGracefulStop, func(context.Context, *ResidentWorker) bool { return true })
	}()
	<-child.entered
	cancel()
	if <-result {
		t.Fatal("retired before owned child exit was observed")
	}
	after, err := workerdescriptors.Read(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("descriptor changed before exit: %v", err)
	}
	close(child.done)
	if !supervisor.retireWorkerAfterStopWithProof(t.Context(), worker, retireGracefulStop, func(context.Context, *ResidentWorker) bool { return true }) {
		t.Fatal("retirement failed after owned child completed")
	}
	if _, err := workerdescriptors.Read(path); !os.IsNotExist(err) {
		t.Fatalf("descriptor remains after retirement: %v", err)
	}
}

func TestOwnedRetirementDoesNotRemoveReplacement(t *testing.T) {
	dir := testDescriptorDir(t)
	path := filepath.Join(dir, "worker.json")
	worker := NewResidentWorker("worker", WorkerDescriptor{WorkerID: "worker"}, path)
	supervisor := &Supervisor{log: NewRotatingLog(filepath.Join(dir, "daemon.log")), roster: NewAgentRoster()}
	child := &syntheticOwnedChild{done: make(chan struct{}), entered: make(chan struct{})}
	instance, start := "generation-one", "start-one"
	descriptor := workerProcessDescriptor(worker.DescriptorSnapshot())
	descriptor.PID, descriptor.ProcessStartID, descriptor.WorkerInstanceID = uint64(child.ID()), &start, &instance
	if err := supervisor.PublishSpawnedWorkerDescriptor(t.Context(), worker, descriptor, WorkerSpawnUnsynced, &SpawnedWorker{Child: child}); err != nil {
		t.Fatal(err)
	}
	result := make(chan bool, 1)
	go func() {
		result <- supervisor.retireWorkerAfterStopWithProof(t.Context(), worker, retireGracefulStop, func(context.Context, *ResidentWorker) bool { return true })
	}()
	<-child.entered
	replacement := "generation-two"
	descriptor.WorkerInstanceID = &replacement
	replacementChild := &syntheticOwnedChild{done: make(chan struct{}), entered: make(chan struct{})}
	if err := supervisor.PublishSpawnedWorkerDescriptor(t.Context(), worker, descriptor, WorkerSpawnUnsynced, &SpawnedWorker{Child: replacementChild}); err != nil {
		t.Fatal(err)
	}
	before, err := workerdescriptors.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	close(child.done)
	if <-result {
		t.Fatal("old generation retired replacement")
	}
	after, err := workerdescriptors.Read(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("replacement descriptor changed: %v", err)
	}
	close(replacementChild.done)
}

func TestAdoptedRetirementDoesNotWaitForOwnedChild(t *testing.T) {
	dir := testDescriptorDir(t)
	path := filepath.Join(dir, "worker.json")
	descriptor := WorkerDescriptor{WorkerID: "worker", PID: 123456789}
	worker := NewResidentWorker("worker", descriptor, path)
	supervisor := &Supervisor{log: NewRotatingLog(filepath.Join(dir, "daemon.log")), roster: NewAgentRoster()}
	if err := PersistWorker(path, descriptor); err != nil {
		t.Fatal(err)
	}
	if !supervisor.retireWorkerAfterStopWithProof(t.Context(), worker, retireGracefulStop, func(context.Context, *ResidentWorker) bool { return true }) {
		t.Fatal("adopted worker retirement required owned child wait")
	}
	if _, err := workerdescriptors.Read(path); !os.IsNotExist(err) {
		t.Fatalf("descriptor remains after retirement: %v", err)
	}
}
