package core

import (
	"context"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestInitialHarnessDigestWithRestoredHistory(t *testing.T) {
	for _, deferred := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "daemon"}[deferred], func(t *testing.T) {
			dir := t.TempDir()
			manager := NewSessionManager(dir)
			message, ok := JSONRoundTrip[agent.AgentMessage, types.AgentMessage](agent.User("restored history"))
			if !ok {
				t.Fatal("convert history")
			}
			if _, err := manager.AppendMessage(message); err != nil {
				t.Fatal(err)
			}
			model := agent.Model{ID: "m", Name: "m", API: "openai-completions", Provider: "test", BaseURL: "http://localhost", ContextWindow: 1000, MaxTokens: 100}
			provider := agent.NewScriptedProvider(model)
			stream := func(ctx context.Context, m agent.Model, l agent.LlmContext, o agent.StreamRequestOptions) (agent.ModelStream, error) {
				return provider.Stream(ctx, m, l, o)
			}
			engine, err := CreateSession(context.Background(), &SessionEngineConfig{CWD: dir, AgentDir: dir, Model: &model, StreamFn: stream, SessionManager: manager, DeferInitialHarnessDigest: deferred})
			if err != nil {
				t.Fatal(err)
			}
			messages := engine.Session.Agent.State().Messages
			if got := LatestContextDigestDetails(messages); (got == nil) != deferred {
				t.Fatalf("startup digest = %v; deferred = %v", got, deferred)
			}
			if got := engine.Session.DigestPending.Load(); got != deferred {
				t.Fatalf("pending = %v; deferred = %v", got, deferred)
			}
			if deferred {
				row, err := engine.Session.PendingDigestPromptRow()
				if err != nil || row == nil {
					t.Fatalf("pending digest row = %v, err = %v", row, err)
				}
			}
		})
	}
}
