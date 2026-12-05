//go:build unix

package daemon

import (
	"os/exec"
	"syscall"
	"testing"
)

func TestSignalProcessGroupTerminatesLeader(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exec sleep 30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = signalProcessGroup(cmd.Process.Pid, true)
			_ = cmd.Wait()
		}
	}()

	if !processGroupExists(cmd.Process.Pid) {
		t.Fatal("started process group was not found")
	}
	if !signalProcessGroup(cmd.Process.Pid, true) {
		t.Fatal("could not signal the process group")
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("process group leader exited without the requested signal")
	}
	if processGroupExists(cmd.Process.Pid) {
		t.Fatal("process group remained after its leader was reaped")
	}
}
