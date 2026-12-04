package cli

import (
	"os/exec"
	"testing"
)

func TestForceKillDaemonConfirmsProcessDeath(t *testing.T) {
	child := exec.Command("sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	if !forceKillDaemon(uint32(child.Process.Pid)) {
		t.Fatal("kill did not confirm process exit")
	}
	if err := <-done; err != nil {
		if _, ok := err.(*exec.ExitError); !ok {
			t.Fatal(err)
		}
	}
}
func TestStopTrackedProcessRejectsReusedPIDIdentity(t *testing.T) {
	child := exec.Command("sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	wrong := "not-the-current-start-id"
	if stopTrackedProcess(uint32(child.Process.Pid), &wrong) {
		t.Fatal("accepted mismatched process start id")
	}
	if !isAlive(uint32(child.Process.Pid)) {
		t.Fatal("mismatched identity must leave process alive")
	}
}
func TestTerminateVerifiedListenerStopsAndReaps(t *testing.T) {
	child := exec.Command("sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	pid := uint32(child.Process.Pid)
	reaped := make(chan error, 1)
	go func() { reaped <- child.Wait() }()
	listener := DiscoveredDaemonProcess{PID: pid, SocketPath: "/tmp/not-a-socket"}
	if !terminateVerifiedListener(listener) {
		t.Fatal("listener process did not terminate")
	}
	if err := <-reaped; err != nil {
		if _, ok := err.(*exec.ExitError); !ok {
			t.Fatal(err)
		}
	}
}
