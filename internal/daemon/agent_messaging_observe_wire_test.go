package daemon

import (
	"bufio"
	"encoding/json"
	"net"
	"path/filepath"
	"sync"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func observeFixture(t *testing.T, roster, messages any) *LinkAgentObserveController {
	t.Helper()
	path := filepath.Join(t.TempDir(), "supervisor.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = conn.Write([]byte("{\"type\":\"daemon_hello\"}\n"))
				line, err := bufio.NewReader(conn).ReadBytes('\n')
				if err != nil {
					return
				}
				var request struct {
					ID      string         `json:"id"`
					Command map[string]any `json:"command"`
				}
				if json.Unmarshal(line, &request) != nil {
					return
				}
				data := messages
				if request.Command["type"] == "list_agent_peers" {
					data = roster
				}
				response, _ := json.Marshal(map[string]any{"type": "response", "id": request.ID, "success": true, "data": data})
				_, _ = conn.Write(append(response, '\n'))
			}()
		}
	}()
	summary := map[string]any{"id": "parent-active", "activeSessionId": "parent-active", "sessionId": "parent-session"}
	return NewLinkAgentObserveController(NewSupervisorLink(path), "parent-active", "", &sync.Mutex{}, &summary, nil, nil)
}

func TestObserveRejectsMissingRoster(t *testing.T) {
	controller := observeFixture(t, map[string]any{}, nil)
	if _, err := controller.ListAgents(core.AgentListNuclearFamily); err == nil {
		t.Fatal("missing roster silently accepted")
	}
}

