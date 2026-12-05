package daemon

import (
	"context"
	"testing"
)

func TestRLMChildrenGetterDoesNotBeginLiveObservation(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	host := NewSupervisorChildSessions(nil, "", "", "")
	engine.children = host
	callbacks := (&Worker{Engine: engine}).workerStateGetters()
	rows, err := callbacks.RLMChildren(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("RLM children = %d rows, want none", len(rows))
	}
	if got := host.observationRequests.Load(); got != 0 {
		t.Fatalf("live observations started = %d, want none", got)
	}
}
