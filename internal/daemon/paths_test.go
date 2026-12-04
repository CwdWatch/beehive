package daemon

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestDaemonLogPathHashesSocket(t *testing.T) {
	a := DaemonLogPath("/tmp/beehive-1/daemon.sock", "/ad")
	b := DaemonLogPath("/tmp/beehive-2/daemon.sock", "/ad")
	if filepath.Dir(a) != "/ad/logs" || !strings.Contains(filepath.Base(a), "daemon.sock.") || a == b {
		t.Fatalf("unexpected socket log paths: %q, %q", a, b)
	}
}
