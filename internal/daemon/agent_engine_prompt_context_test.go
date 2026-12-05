package daemon

import (
	"context"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestLazySessionAdoptionReplaysAdmittedPromptAtBoundary(t *testing.T) {
	manager := core.NewSessionManager(t.TempDir())
	manager.AdoptEntries(core.ParseSessionEntries(`{"type":"message","id":"before","parentId":null,"timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","timestamp":1767225600000,"content":[{"type":"text","text":"prior"}]}}
{"type":"message","id":"admitted","parentId":"before","timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","timestamp":1767225600000,"content":[{"type":"text","text":"current"}]}}`))
	loop := agent.NewAgent(agent.AgentOptions{})
	built := &core.SessionEngine{Session: &core.AgentSession{Agent: loop, Session: manager}}
	engine := &AgentSessionEngine{}
	engine.CapturePromptContextBoundary(new("before"))
	if _, err := engine.Session(context.Background(), func(context.Context) (any, error) { return built, nil }); err != nil {
		t.Fatal(err)
	}
	messages := loop.State().Messages
	if len(messages) != 1 || messages[0].User == nil {
		t.Fatalf("model context does not stop at the saved boundary: %#v", messages)
	}
	id, err := manager.AppendMessageRetained(types.AgentMessage{Role: "user"})
	if err != nil || id != "admitted" || engine.PromptContextBoundary() != nil {
		t.Fatalf("prompt replay did not reuse its durable row: id=%q err=%v boundary=%#v", id, err, engine.PromptContextBoundary())
	}
}
