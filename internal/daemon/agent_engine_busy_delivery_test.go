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
	for _, tc := range []struct {
		name        string
		count       int
		failPrimary bool
	}{
		{name: "one consumed by active turn", count: 1},
		{name: "two consumed by active turn", count: 2},
		{name: "two drained after failure", count: 2, failPrimary: true},
	} {
		t.Run(tc.name, func(t *testing.T) { checkBusyCustomFollowUps(t, tc.count, tc.failPrimary) })
	}
}

func checkBusyCustomFollowUps(t *testing.T, count int, failPrimary bool) {
	t.Helper()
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
			if failPrimary {
				http.Error(w, "fixture failure", http.StatusBadRequest)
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
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"retry":{"enabled":false,"failover":{"enabled":false}}}`), 0600); err != nil {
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
	primary, queued := make(chan error, 1), make(chan error, count)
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
	for i := range count {
		go func() {
			row := fmt.Appendf(nil, `{"customType":"fixture-%d","content":"queued follow-up","display":true,"timestamp":1}`, i)
			queued <- engine.RunPrompt(ctx, PromptRequest{Source: "user", StreamingBehavior: new("followUp"), CustomMessage: row}, func(event EngineEvent) bool {
				if event.Type == "assistant_message" {
					secondaryEvents.Add(1)
				}
				return true
			})
		}()
	}
	for {
		seats.mu.Lock()
		parked, changed := seats.parked, seats.changed
		seats.mu.Unlock()
		if parked == count {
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
	if len(loop.FollowUpPreviews()) != count || len(loop.SteeringPreviews()) != 0 {
		t.Fatal("custom prompt entered the wrong queue")
	}
	unblock()
	for i := 0; i <= count; i++ {
		done := queued
		if i == 0 {
			done = primary
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	messages := loop.State().Messages
	rows := make(map[string]int)
	for _, message := range messages {
		if kind, ok := message.Payload["customType"].(string); message.Role == "custom" && ok {
			rows[kind]++
		}
	}
	for i := range count {
		if got := rows[fmt.Sprintf("fixture-%d", i)]; got != 1 {
			t.Errorf("follow-up %d appeared %d times", i, got)
		}
	}
	last := messages[len(messages)-1].Assistant
	var wantSecondary int32
	if failPrimary {
		wantSecondary = int32(count)
	}
	if requests.Load() != int32(count+1) || secondaryEvents.Load() != wantSecondary || loop.HasQueuedMessages() || last == nil || last.StopReason != agent.StopReasonStop {
		t.Fatalf("provider requests=%d custom rows=%v duplicate events=%d", requests.Load(), rows, secondaryEvents.Load())
	}
}
