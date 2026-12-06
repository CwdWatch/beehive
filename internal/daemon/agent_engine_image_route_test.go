package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveTurnRoutesImagesWithoutChangingSessionModel(t *testing.T) {
	image := json.RawMessage(`{"type":"image","data":"YQ==","mimeType":"image/png"}`)
	for _, tc := range []struct {
		name      string
		request   PromptRequest
		settings  string
		wantModel string
	}{
		{name: "direct", request: PromptRequest{Message: "describe", Images: []json.RawMessage{image}}, settings: `{"imageModel":"local/vision"}`, wantModel: "vision"},
		{name: "batch", request: PromptRequest{Message: "describe", Batch: []PromptBatchRow{{Text: "attachment", Images: []json.RawMessage{image}}}}, settings: `{"imageModel":"local/vision"}`, wantModel: "vision"},
		{name: "custom", request: PromptRequest{CustomMessage: json.RawMessage(`{"customType":"fixture","content":[{"type":"image","data":"YQ==","mimeType":"image/png"}],"display":true,"timestamp":1}`)}, settings: `{"imageModel":"local/vision"}`, wantModel: "vision"},
		{name: "missing route", request: PromptRequest{Message: "describe", Images: []json.RawMessage{image}}, settings: `{}`},
		{name: "disallowed route", request: PromptRequest{Message: "describe", Images: []json.RawMessage{image}}, settings: `{"imageModel":"local/vision","allowedModels":["local/text"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trace := make(chan []byte, 2)
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				trace <- body
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			}))
			defer provider.Close()
			dir := t.TempDir()
			models := fmt.Sprintf(`{"providers":{"local":{"api":"openai-completions","baseUrl":%q,"apiKey":"fixture","models":[{"id":"text","name":"Text","input":["text"]},{"id":"vision","name":"Vision","input":["text","image"]}]}}}`, provider.URL+"/v1")
			for name, body := range map[string]string{"models.json": models, "settings.json": tc.settings} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, Provider: new("local"), Model: new("text"), TelemetryDisabled: new(true)})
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
			request := tc.request
			request.Source = "user"
			err = engine.RunPrompt(ctx, request, func(EngineEvent) bool { return true })
			if tc.wantModel == "" {
				if err == nil || len(trace) != 0 {
					t.Fatalf("unusable route: err=%v, requests=%d", err, len(trace))
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case body := <-trace:
				var payload struct{ Model string }
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Fatal(err)
				}
				if payload.Model != tc.wantModel || !strings.Contains(string(body), "data:image/png;base64,YQ==") {
					t.Fatalf("request model = %q, image preserved = %t", payload.Model, strings.Contains(string(body), "data:image/png;base64,YQ=="))
				}
			default:
				t.Fatal("provider did not receive the prompt")
			}
			model, err := engine.SessionModel()
			if err != nil || model.ID != "text" || engine.BuiltHandles().TurnAgent.State().Model.ID != "text" {
				t.Fatalf("route changed the session model: %s, %v", model.ID, err)
			}
		})
	}
}
