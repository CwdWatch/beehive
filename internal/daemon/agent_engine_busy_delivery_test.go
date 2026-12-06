package daemon

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestBusyCustomFollowUpSettlesAfterActiveTurn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"fixture\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer provider.Close()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	dir := t.TempDir()
	models := fmt.Sprintf(`{"providers":{"local":{"api":"openai-completions","baseUrl":%q,"apiKey":"fixture","models":[{"id":"text","name":"Text"}]}}}`, provider.URL+"/v1")
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, Provider: new("local"), Model: new("text"), TelemetryDisabled: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		engine.Close()
		if handles := engine.BuiltHandles(); handles != nil && handles.Session != nil && handles.Session.Provisioner != nil {
			handles.Session.Provisioner.KillAndWait()
		}
	})
	primary, queued := make(chan error, 1), make(chan error, 1)
	go func() {
		primary <- engine.RunPrompt(ctx, PromptRequest{Message: "primary", Source: "user"}, func(EngineEvent) bool { return true })
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	loop := engine.BuiltHandles().TurnAgent
	seats, releaseSeats := acquireRunOnceSeatState(loop)
	defer releaseSeats()
	var secondaryEvents atomic.Int32
	go func() {
		queued <- engine.RunPrompt(ctx, PromptRequest{Source: "user", StreamingBehavior: new("followUp"), CustomMessage: []byte(`{"customType":"fixture","content":"queued follow-up","display":true,"timestamp":1}`)}, func(EngineEvent) bool { secondaryEvents.Add(1); return true })
	}()
	for {
		seats.mu.Lock()
		parked, changed := seats.parked, seats.changed
		seats.mu.Unlock()
		if parked == 1 {
			break
		}
		select {
		case err := <-queued:
			t.Fatalf("queued prompt settled before the running turn: %v", err)
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if len(loop.FollowUpPreviews()) != 1 || len(loop.SteeringPreviews()) != 0 {
		t.Fatal("custom prompt entered the wrong queue")
	}
	unblock()
	for _, done := range []<-chan error{primary, queued} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	rows := 0
	for _, message := range loop.State().Messages {
		if message.Role == "custom" && message.Payload["customType"] == "fixture" {
			rows++
		}
	}
	if requests.Load() != 2 || rows != 1 || secondaryEvents.Load() != 0 || loop.HasQueuedMessages() || loop.State().Messages[len(loop.State().Messages)-1].Assistant.StopReason != agent.StopReasonStop {
		t.Fatalf("provider requests=%d custom rows=%d duplicate events=%d", requests.Load(), rows, secondaryEvents.Load())
	}
}
