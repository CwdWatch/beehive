package cli

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const daemonStartupTimeout = 30 * time.Second

func probeDaemon(socket string) bool {
	c, e := net.DialTimeout("unix", socket, 150*time.Millisecond)
	if e != nil {
		return false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(250 * time.Millisecond))
	return true
}
func EnsureDaemonRunning(ctx context.Context, socket, cwd string) error {
	if probeDaemon(socket) {
		return nil
	}
	if e := os.MkdirAll(filepath.Dir(socket), 0700); e != nil {
		return e
	}
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	cmd := exec.Command(exe, "--mode", "daemon", "--daemon-socket", socket)
	cmd.Dir = cwd
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.Stdin = nil
	if e = cmd.Start(); e != nil {
		return e
	}
	_ = cmd.Process.Release()
	deadline := time.NewTimer(daemonStartupTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		if probeDaemon(socket) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("Timed out waiting for the Beehive daemon to start on %s. Run: beehive shutdown --force, then retry the original command.", socket)
		case <-tick.C:
		}
	}
}
