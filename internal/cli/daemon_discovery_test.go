package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func fixtureDaemonRoot(dir string) DaemonStateRoot {
	agent := filepath.Join(dir, "agent")
	socketDir := filepath.Join(agent, "sockets")
	return DaemonStateRoot{Path: agent, AgentDir: agent, SocketDir: &socketDir, DefaultSocketPath: filepath.Join(socketDir, "daemon.sock")}
}
func TestDaemonStateRootOwnershipAndPinnedSocket(t *testing.T) {
	root := fixtureDaemonRoot("/fixture")
	if !stateRootMatches(root, root.DefaultSocketPath) || !stateRootMatches(root, filepath.Join(*root.SocketDir, "other.sock")) || !stateRootMatches(root, filepath.Join(root.AgentDir, "nested", "daemon.sock")) {
		t.Fatal("expected root-owned socket")
	}
	if stateRootMatches(root, "/tmp/other-root/daemon.sock") {
		t.Fatal("accepted other root")
	}
	root.DefaultSocketPath = "/pins/b.sock"
	root.SocketDir = nil
	if !stateRootMatches(root, root.DefaultSocketPath) || stateRootMatches(root, "/pins/c.sock") {
		t.Fatal("pinned root claimed unrelated socket")
	}
}
func TestWorkerSocketPathIsScopedToItsDirectory(t *testing.T) {
	dir := "/fixture/agent/sockets"
	for _, tc := range []struct {
		socket, dir string
		want        bool
	}{{dir + "/worker-abc.sock", dir, true}, {dir + "/daemon.sock", dir, false}, {dir + "/nested/worker-a.sock", dir, false}, {dir + "/worker-a.sock", "/fixture/other", false}} {
		if got := isWorkerSocketPath(tc.socket, tc.dir); got != tc.want {
			t.Errorf("isWorkerSocketPath(%q,%q)=%v", tc.socket, tc.dir, got)
		}
	}
}
func TestDiscoveryReportsOrphanSocketInFixtureRoot(t *testing.T) {
	root := fixtureDaemonRoot(t.TempDir())
	if err := os.MkdirAll(*root.SocketDir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(*root.SocketDir, "leftover.sock")
	boundPath := filepath.Join(*root.SocketDir, "bound.sock")
	listener, err := types.BindTransport(boundPath)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(boundPath, path); err != nil {
		listener.Close()
		t.Fatal(err)
	}
	if err = listener.Close(); err != nil {
		t.Fatal(err)
	}
	infos := discoverDaemons(root)
	if len(infos) != 1 || infos[0].SocketPath != path || infos[0].Status != DaemonOrphanFile || infos[0].IsDefault {
		t.Fatalf("unexpected discovery: %#v", infos)
	}
}
func TestNamedPipeDiscoveryDoesNotReportAbsentEndpoint(t *testing.T) {
	root := fixtureDaemonRoot(t.TempDir())
	if got := discoverDaemonsWithApp(root, true, AppName); len(got) != 0 {
		t.Fatalf("unexpected endpoint: %#v", got)
	}
}
func TestDaemonTableIsPlainWhenStdoutIsPiped(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	if err := os.Unsetenv("NO_COLOR"); err != nil {
		t.Fatal(err)
	}
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	stdout := os.Stdout
	os.Stdout = write
	t.Cleanup(func() { os.Stdout = stdout })
	got := FormatDaemonListTable([]DaemonInfo{{SocketPath: "é.sock", Status: DaemonCurrent, IsDefault: true}})
	want := "socket    pid  version  status   sessions  uptime\né.sock *                current                  \n\n* default background service"
	if got != want {
		t.Fatalf("table = %q, want %q", got, want)
	}
}
func TestShutdownQuietPeriodRequiresFullInterval(t *testing.T) {
	since := uint64(1000)
	if evaluateShutdownQuietPeriod(1999, &since) || !evaluateShutdownQuietPeriod(2000, &since) || evaluateShutdownQuietPeriod(999, &since) {
		t.Fatal("incorrect quiet-period decision")
	}
}
