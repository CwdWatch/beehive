package daemon

import (
	"context"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestOwnedStopWithoutStartIDUsesProcessHandle(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("pidfd signaling is not supported")
	}
	dir := t.TempDir()
	cmd := exec.Command("/bin/sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	child := newOperatingSystemWorker(cmd, uint32(cmd.Process.Pid))
	t.Cleanup(func() { _ = child.Kill() })
	if err := cmd.Process.WithHandle(func(uintptr) {}); err != nil {
		t.Skipf("process handle unavailable: %v", err)
	}
	instance := "generation"
	descriptor := WorkerDescriptor{WorkerID: "worker", PID: uint64(child.ID()), WorkerInstanceID: &instance}
	worker := NewResidentWorker("worker", descriptor, filepath.Join(dir, "worker.json"))
	supervisor := &Supervisor{log: NewRotatingLog(filepath.Join(dir, "daemon.log")), roster: NewAgentRoster()}
	if err := supervisor.PublishSpawnedWorkerDescriptor(t.Context(), worker, workerProcessDescriptor(descriptor), WorkerSpawnUnsynced, &SpawnedWorker{Child: child}); err != nil {
		t.Fatal(err)
	}
	if !supervisor.retireWorkerAfterStop(t.Context(), worker, retireGracefulStop) {
		t.Fatal("failed to stop and retire matching owned worker without start ID")
	}
}

func TestAdoptedStopWithoutStartIDRetainsLiveWorker(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux process identity control")
	}
	cmd := exec.Command("/bin/sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
	})

	dir := testDescriptorDir(t)
	path := filepath.Join(dir, "worker.json")
	instance := "generation"
	descriptor := WorkerDescriptor{WorkerID: "worker", PID: uint64(cmd.Process.Pid), WorkerInstanceID: &instance}
	worker := NewResidentWorker("worker", descriptor, path)
	supervisor := &Supervisor{log: NewRotatingLog(filepath.Join(dir, "daemon.log")), roster: NewAgentRoster()}
	if err := supervisor.PublishSpawnedWorkerDescriptor(t.Context(), worker, workerProcessDescriptor(descriptor), WorkerSpawnUnsynced, nil); err != nil {
		t.Fatal(err)
	}
	before, err := workerdescriptors.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if supervisor.retireWorkerAfterStop(ctx, worker, retireGracefulStop) {
		t.Fatal("retired adopted worker without a start ID")
	}
	after, err := workerdescriptors.Read(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("adopted descriptor changed or disappeared: %v", err)
	}
	select {
	case err := <-done:
		// Preserve the result for cleanup, which owns reaping the child.
		done <- err
		t.Fatalf("adopted child exited during stop: %v", err)
	default:
	}
}
