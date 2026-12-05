package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

func TestEnsureDaemonRunningRefusesToReplaceActiveStaleDaemon(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "daemon.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Skipf("Unix sockets are unavailable: %v", err)
	}
	defer listener.Close()

	serverResult := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverResult <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		_, err = fmt.Fprintf(conn, `{"type":"daemon_hello","protocol":{"name":%q,"version":%d},"schemaId":"old-schema"}
`, types.DaemonProtocolName, types.DaemonProtocolVersion)
		if err != nil {
			serverResult <- err
			return
		}
		line, err := bufio.NewReader(conn).ReadBytes('\n')
		if err != nil {
			serverResult <- err
			return
		}
		var request struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(line, &request); err != nil {
			serverResult <- err
			return
		}
		response := map[string]any{
			"type": "response", "id": request.ID, "command": "list", "success": true,
			"data": map[string]any{"sessions": []any{map[string]any{"isSessionActive": true}}},
		}
		serverResult <- json.NewEncoder(conn).Encode(response)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err = EnsureDaemonRunning(ctx, socket, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "active work") {
		t.Fatalf("EnsureDaemonRunning error = %v, want incompatible active-daemon error", err)
	}
	if serverErr := <-serverResult; serverErr != nil {
		t.Fatalf("fake daemon: %v", serverErr)
	}
}
