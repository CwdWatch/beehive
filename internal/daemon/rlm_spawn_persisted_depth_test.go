package daemon

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestSpawnChildUsesPersistedParentDepth(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "root.jsonl")
	parent := filepath.Join(dir, "parent.jsonl")
	if err := os.WriteFile(root, []byte(`{"type":"session","version":3,"id":"root","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	row := fmt.Sprintf(`{"type":"session","version":3,"id":"parent","timestamp":"2026-01-01T00:00:01.000Z","cwd":"/work","parentSession":%q,"rlmDepth":1}`, root)
	if err := os.WriteFile(parent, []byte(row+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", filepath.Join(dir, "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	created := make(chan map[string]any, 1)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
			line, _ := bufio.NewReader(conn).ReadString('\n')
			cmd, err := ParseDaemonCommandLine(line)
			if err == nil && cmd.Type == "create" {
				var payload map[string]any
				_ = json.Unmarshal(cmd.Command, &payload)
				created <- payload
				fmt.Fprintln(conn, `{"id":"link-1","success":false,"error":"captured"}`)
			} else {
				fmt.Fprintln(conn, `{"id":"link-1","success":true,"data":{"peers":[]}}`)
			}
			conn.Close()
		}
	}()
	host := NewSupervisorChildSessions(NewSupervisorLink(listener.Addr().String()), "", "parent", "token")
	host.SetAgentDir(dir)
	model := "local/text"
	host.SetIdentity(ParentIdentity{SessionFile: &parent, CWD: &dir, Model: &model, RLMDepth: 0, RLMMaxDepth: 3})
	_, err = host.Spawn(core.RlmSpawnRequest{Prompt: "test"})
	if err == nil {
		t.Fatal("expected mock create error")
	}
	select {
	case payload := <-created:
		config := payload["config"].(map[string]any)
		metadata := payload["runtimeMetadata"].(map[string]any)
		if config["rlmDepth"] != float64(2) || metadata["rlmDepth"] != float64(2) {
			t.Fatalf("child depth: config=%v metadata=%v, want 2", config["rlmDepth"], metadata["rlmDepth"])
		}
	default:
		t.Fatalf("spawn never reached create: %v", err)
	}
}
