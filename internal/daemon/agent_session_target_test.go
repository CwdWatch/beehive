package daemon

import (
	"bufio"
	"encoding/json"
	"net"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestSessionOperationsResolveFamilyName(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "supervisor.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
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
				success := true
				var data any = map[string]any{}
				if request.Command["type"] == "list_agent_peers" {
					data = map[string]any{"sessions": []any{map[string]any{"id": "kid-active", "sessionId": "kid-session", "sessionName": "kid", "parentSessionId": "parent-session"}}}
				} else if request.Command["activeSessionId"] != "kid-active" {
					success = false
				}
				response, _ := json.Marshal(map[string]any{"type": "response", "id": request.ID, "success": success, "data": data, "error": "Unknown active session: kid"})
				_, _ = conn.Write(append(response, '\n'))
			}()
		}
	}()
	summary := map[string]any{"sessionId": "parent-session"}
	engine := &AgentSessionEngine{config: AgentEngineConfig{SupervisorLink: &SupervisorLinkConfig{ActiveSessionID: "parent-active"}}, link: NewSupervisorLink(socket), ownSummary: summary}
	handlers := engine.ExtraHostHandlers()
	handler, ok := handlers.Get("rlm.session.context")
	if !ok {
		t.Fatal("session handler missing")
	}
	for _, op := range []string{"get", "set", "prompt", "resume", "compact"} {
		data, _ := json.Marshal(map[string]any{"op": op, "session": "kid", "message": "hello", "messages": []any{}})
		if _, err := handler(core.HostRequestPayload{Data: data}); err != nil {
			t.Errorf("%s by family name: %v", op, err)
		}
	}
}
