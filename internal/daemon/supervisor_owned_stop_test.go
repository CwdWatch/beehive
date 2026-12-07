package daemon

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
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
