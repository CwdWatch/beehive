package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestWorkerGoalPromptEndToEnd(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	model := types.Model{ID: "fixture", Provider: "fixture", Api: "openai-completions"}
	manager := core.Persisted(dir, dir)
	driver := core.NewGoalDriver()
	if _, err := driver.Start(manager, "synthetic objective", nil); err != nil {
		t.Fatal(err)
	}
	live := &core.SessionEngine{Session: core.NewAgentSession(agent.NewAgent(agent.AgentOptions{}), manager, nil), GoalDriver: driver}
	engine.SetCoreSessionFactory(func() (types.Model, error) { return model, nil }, func(context.Context, types.Model) (any, error) { return live, nil })
	worker := NewWorker(WorkerConfig{AgentDir: dir, ActiveSessionID: "fixture"}, engine)
	setCreatedForTest(worker)
	if err := worker.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(worker.Stop)
	if result := worker.HandlePrompt(json.RawMessage(`{"message":"/goal clear"}`), true); !result.Success {
		t.Fatalf("goal: %+v", result)
	}
	if state := core.LatestPersistedGoalState(manager); state.Status != types.GoalStatusIdle {
		t.Fatalf("goal not cleared: %+v", state)
	}
}

func TestAssembledWorkerGoal(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	t.Setenv("BEEHIVE_KERNEL_PYTHON", "/bin/false")
	t.Setenv("DO_NOT_TRACK", "1")
	script := json.RawMessage(`{"engine":"faux","modelId":"goal-fixture","responses":["fixture response"]}`)
	config := WorkerConfig{AgentDir: dir, Script: script}
	built, err := workerEngineFromConfig(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(config, built)
	if err := worker.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		worker.Stop()
		if e, ok := worker.Engine.(*AgentSessionEngine); ok {
			e.Close()
		}
	})
	payload, _ := json.Marshal(map[string]any{"cwd": dir})
	if result := worker.HandleCreate(context.Background(), payload); !result.Success {
		t.Fatalf("create: %v", responseError(result))
	}
	if result := worker.HandlePrompt(json.RawMessage(`{"message":"/goal --budget 1 synthetic objective"}`), true); !result.Success {
		t.Fatalf("goal: %+v", result)
	}
	engine := worker.Engine.(*AgentSessionEngine)
	state := engine.CurrentGoalState()
	if state == nil || state.Objective == nil || *state.Objective != "synthetic objective" {
		t.Fatalf("goal state = %+v", state)
	}
	manager := engine.BuiltHandles().Session.Session.Session
	reopened := core.OpenSession(dir, dir, manager.SessionFile())
	if got := core.LatestPersistedGoalState(reopened); got.Objective == nil || *got.Objective != "synthetic objective" {
		t.Fatalf("persisted = %+v", got)
	}
	for _, message := range reopened.ActiveContext().Messages {
		var custom types.CustomMessage
		if json.Unmarshal(message.Raw, &custom) == nil && custom.CustomType == core.GoalContextCustomType && strings.Contains(custom.Content.Text, "synthetic objective") {
			return
		}
	}
	t.Fatal("the goal prompt is missing from the reopened transcript")
}

func TestSessionArtifactDirResolvesNestedDatabaseSessions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	transcripts, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct{ id, header string }{
		{"root", `{"type":"session","id":"root"}`},
		{"child", `{"type":"session","id":"child","parentSession":"root"}`},
		{"grandchild", `{"type":"session","id":"grandchild","parentSession":"child"}`},
	} {
		if err := transcripts.Create(context.Background(), row.id, row.header); err != nil {
			t.Fatal(err)
		}
	}
	want := filepath.Join(home, "session-artifacts", "root", "sub-child", "child", "sub-grandchild", "grandchild")
	if err := os.MkdirAll(want, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := core.SessionArtifactDirForLog("grandchild"); got == nil || *got != want {
		t.Fatalf("artifact directory = %v, want %s", got, want)
	}
}
