package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestSemanticRetryUsesSameRequestIDAfterReplacement(t *testing.T) {
	var ids []string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ids = append(ids, r.Header.Get(core.ModelRequestIDHeader))
		if len(ids) == 1 {
			http.Error(w, "temporary server error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer provider.Close()
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	t.Setenv("BEEHIVE_KERNEL_PYTHON", filepath.Join(dir, "unused-python"))
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"retry":{"maxRetries":1,"baseDelayMs":1}}`), 0600); err != nil {
		t.Fatal(err)
	}
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir, Provider: new("local"), Model: new("fixture"), APIKey: new("fixture")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	model := types.Model{Provider: "local", ID: "fixture", Name: "Fixture", Api: "openai-completions", BaseURL: provider.URL + "/v1", Input: []types.ModelInput{"text"}, ContextWindow: 100000, MaxTokens: 1000}
	engine.SetModelRegistry(core.NewModelRegistryWithAuth([]types.Model{model}, engine.requestAuthStore()))
	first := filepath.Join(dir, "first.jsonl")
	second := filepath.Join(dir, "second.jsonl")
	if err := engine.ConfigureRLMIdentity(RlmSessionIdentity{SessionID: new("first"), SessionFile: &first}); err != nil {
		t.Fatal(err)
	}
	if err := engine.EnsureCoreSessionAsync(t.Context(), model); err != nil {
		t.Fatal(err)
	}
	if err := engine.TeardownForReplacement(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := engine.ConfigureRLMIdentity(RlmSessionIdentity{SessionID: new("second"), SessionFile: &second}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := engine.RunPrompt(ctx, PromptRequest{Message: "hello", Source: "user"}, func(EngineEvent) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] == "" || ids[0] != ids[1] {
		t.Fatalf("retry request IDs = %q", ids)
	}
	firstDir := core.SessionArtifactDirForLog(first)
	secondDir := core.SessionArtifactDirForLog(second)
	oldRows, _, err := core.ReadSemanticEdgeLedger(filepath.Join(*firstDir, core.SemanticEdgesLedgerFilename))
	if err != nil {
		t.Fatal(err)
	}
	newRows, _, err := core.ReadSemanticEdgeLedger(filepath.Join(*secondDir, core.SemanticEdgesLedgerFilename))
	if err != nil {
		t.Fatal(err)
	}
	if len(oldRows) != 1 {
		t.Fatalf("old ledger changed after replacement: %q", oldRows)
	}
	var starts int
	for _, row := range newRows {
		var event core.SemanticEdgeLedgerEvent
		if err := json.Unmarshal(row, &event); err != nil {
			t.Fatal(err)
		}
		if event.Type == "request_started" {
			starts++
			if event.SessionID != "second" || event.RequestID != ids[0] {
				t.Fatalf("wrong request ledger event: %+v", event)
			}
		}
	}
	if starts != 2 {
		t.Fatalf("replacement ledger request events = %d, rows %q", starts, newRows)
	}
}
