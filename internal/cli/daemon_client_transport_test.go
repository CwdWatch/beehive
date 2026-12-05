//go:build linux

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestDaemonClientConnectsLongSocketPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("d", 100))
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "daemon.sock")
	listener, err := types.BindTransport(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := ConnectDaemonClient(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
}
