package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRunWorkerRequiresWorkerRole(t *testing.T) {
	t.Setenv(WorkerRoleEnv, "")
	if err := RunWorker(context.Background()); err == nil {
		t.Fatal("RunWorker succeeded without the worker role environment")
	}
}

func TestWorkerEngineFromConfigSelectsScriptEngine(t *testing.T) {
	fauxScript := json.RawMessage(`{"engine":"faux","responses":["hello"]}`)
	built, err := workerEngineFromConfig(WorkerConfig{AgentDir: t.TempDir(), Script: fauxScript}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fauxEngine, ok := built.(*AgentSessionEngine)
	if !ok {
		t.Fatal("faux script did not select the agent engine")
	}
	if fauxEngine.config.FauxScript == nil || *fauxEngine.config.FauxScript != string(fauxScript) {
		t.Fatalf("agent engine faux script = %v, want %s", fauxEngine.config.FauxScript, fauxScript)
	}

	builtScripted, err := workerEngineFromConfig(WorkerConfig{Script: json.RawMessage(`{"responses":["hello"]}`)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	scripted, ok := builtScripted.(*ScriptedEngine)
	if !ok || scripted == nil {
		t.Fatal("non-faux script did not select the scripted engine")
	}
}

func TestWorkerCloseBeforeServePreventsSocketBinding(t *testing.T) {
	socketPath := filepath.Join(t.TempDir(), "worker.sock")
	engine, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{SocketPath: socketPath}, engine)
	if err := worker.CloseListenerThenCleanupSocket(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := worker.serve(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(socketPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("worker socket state = %v, want no socket", err)
	}
}

func TestWorkerCapturesPromptContextBoundaryOnlyForFileBackedStore(t *testing.T) {
	cases := []struct {
		name     string
		path     string
		leaf     string
		existing string
		want     string
	}{
		{name: "file-backed", path: filepath.Join(t.TempDir(), "session.jsonl"), leaf: "durable-leaf", want: "durable-leaf"},
		{name: "in-memory", leaf: "ephemeral-leaf", existing: "existing-leaf", want: "existing-leaf"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			agentDir := t.TempDir()
			engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: agentDir, AgentDir: agentDir})
			if err != nil {
				t.Fatal(err)
			}
			observed := make(chan *PromptContextBoundary, 1)
			engine.operations.Bind(func(context.Context, PromptRequest, func(EngineEvent) bool) error {
				observed <- engine.PromptContextBoundary()
				return nil
			}, nil, nil, nil)
			if test.existing != "" {
				previous := test.existing
				engine.CapturePromptContextBoundary(&previous)
			}
			worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
			done := make(chan TurnSettle, 1)
			worker.mutateCoreForTest(t, func(core *SessionCore) {
				core.Store = &SessionFile{Path: test.path, LeafID: test.leaf, byID: make(map[string]int)}
				core.setQueue(LaneSteering, []QueuedItem{{Message: "prompt", Priority: PriorityHuman, Policy: TurnQueued, Done: done}})
			})
			if err := worker.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			defer worker.Stop()
			worker.Work <- struct{}{}
			var boundary *PromptContextBoundary
			select {
			case boundary = <-observed:
			case <-time.After(time.Second):
				t.Fatal("worker did not call the engine")
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("worker turn did not settle")
			}
			if boundary == nil || boundary.Empty || boundary.Leaf != test.want {
				t.Fatalf("prompt context boundary = %#v, want leaf %q", boundary, test.want)
			}
		})
	}
}

func TestWorkerPromptBatchDoesNotRepeatAnchor(t *testing.T) {
	agentDir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: agentDir, AgentDir: agentDir})
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan PromptRequest, 1)
	engine.operations.Bind(func(_ context.Context, request PromptRequest, _ func(EngineEvent) bool) error {
		requests <- request
		return nil
	}, nil, nil, nil)
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active", AgentDir: agentDir}, engine)
	firstDone := make(chan TurnSettle, 1)
	secondDone := make(chan TurnSettle, 1)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.SteeringMode = "all"
		core.setQueue(LaneSteering, []QueuedItem{
			{Message: "anchor", Priority: PriorityHuman, Policy: TurnQueued, Done: firstDone},
			{Message: "co-delivered", Priority: PriorityHuman, Policy: TurnQueued, Done: secondDone},
		})
	})
	if err := worker.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer worker.Stop()
	worker.Work <- struct{}{}
	var request PromptRequest
	select {
	case request = <-requests:
	case <-time.After(time.Second):
		t.Fatal("worker did not send a prompt request")
	}
	for _, done := range []chan TurnSettle{firstDone, secondDone} {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("batched worker item did not settle")
		}
	}
	if request.Message != "anchor" || len(request.Batch) != 1 || request.Batch[0].Text != "co-delivered" {
		t.Fatalf("prompt duplicated or lost the anchor: message=%q batch=%+v", request.Message, request.Batch)
	}
}

// A bad model configuration used to start a scripted engine that answered with fake replies.
func TestWorkerEngineConfigErrorIsNotReplacedByScriptedEngine(t *testing.T) {
	t.Setenv("BEEHIVE_MODEL_PROVIDER", "removed-provider")
	t.Setenv("BEEHIVE_MODEL", "gone")
	engine, err := workerEngineFromConfig(WorkerConfig{AgentDir: t.TempDir()}, nil)
	if _, scripted := engine.(*ScriptedEngine); scripted {
		t.Fatalf("config error produced a scripted engine (err=%v)", err)
	}
}
