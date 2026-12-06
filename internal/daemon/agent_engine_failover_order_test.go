package daemon

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestFailoverModelChangeOrderAroundAssistant(t *testing.T) {
	var primaryRequests, backupRequests atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		primaryRequests.Add(1)
		http.Error(w, "temporary failure", http.StatusServiceUnavailable)
	}))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		backupRequests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"recovered\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer backup.Close()
	dir := t.TempDir()
	models := fmt.Sprintf(`{"providers":{"primary":{"api":"openai-completions","baseUrl":%q,"apiKey":"fixture","models":[{"id":"shared","name":"Shared"}]},"backup":{"api":"openai-completions","baseUrl":%q,"apiKey":"fixture","models":[{"id":"shared","name":"Shared"}]}}}`, primary.URL+"/v1", backup.URL+"/v1")
	for name, body := range map[string]string{"models.json": models, "settings.json": `{"retry":{"maxRetries":0,"failover":{"enabled":true,"maxRetries":0}}}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, Provider: new("primary"), Model: new("shared"), TelemetryDisabled: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		engine.Close()
		if handles := engine.BuiltHandles(); handles != nil && handles.Session != nil && handles.Session.Provisioner != nil {
			handles.Session.Provisioner.KillAndWait()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var events []string
	err = engine.RunPrompt(ctx, PromptRequest{Message: "only once", Source: "user"}, func(event EngineEvent) bool {
		switch event.Type {
		case "model_change":
			events = append(events, "model:"+rawStringValue(rawObject(event.Payload)["provider"]))
		case "assistant_message", "tool_result_message", "turn_end", "agent_end", "done":
			events = append(events, event.Type)
		}
		return true
	})
	want := []string{"assistant_message", "turn_end", "agent_end", "model:backup", "assistant_message", "model:primary", "turn_end", "agent_end"}
	if err != nil || !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %v, want %v; error = %v", events, want, err)
	}
}
