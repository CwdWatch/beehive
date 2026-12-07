package core

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestLifecycleFailurePersistsReadableAssistant(t *testing.T) {
	dir := t.TempDir()
	store := Persisted(dir, dir)
	model := agent.Model{ID: "fixture", API: "fixture", Provider: "fixture"}
	loop := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &model}})
	session := NewAgentSession(loop, store, nil)
	defer session.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	const failure = "agent loop stream function is nil"
	if err := loop.Prompt(ctx, agent.PromptText("hello")); err == nil || err.Error() != failure {
		t.Fatalf("prompt error = %v, want %q", err, failure)
	}
	if err := store.FlushNow(); err != nil {
		t.Fatal(err)
	}
	reopened := OpenSession(dir, dir, store.SessionFile())
	for _, row := range reopened.retainedEntries() {
		if row.Type != "message" {
			continue
		}
		var message types.Message
		if err := json.Unmarshal(row.Fields.Values["message"], &message); err != nil {
			t.Fatalf("decode saved message: %v", err)
		}
		if message.Assistant == nil {
			continue
		}
		diagnostics := message.Assistant.Diagnostics
		if len(diagnostics) != 1 || diagnostics[0].Type != "agent_lifecycle_failure" || diagnostics[0].Error == nil || diagnostics[0].Error.Message != failure {
			t.Fatalf("unexpected saved diagnostics: %+v", diagnostics)
		}
		return
	}
	t.Fatal("saved assistant failure missing")
}
