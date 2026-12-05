package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRunWorkerRequiresWorkerRole(t *testing.T) {
	t.Setenv(WorkerRoleEnv, "")
	if err := RunWorker(context.Background()); err == nil {
		t.Fatal("RunWorker succeeded without the worker role environment")
	}
}

func TestWorkerEngineFromConfigSelectsScriptEngine(t *testing.T) {
	fauxScript := json.RawMessage(`{"engine":"faux","responses":["hello"]}`)
	fauxEngine, ok := workerEngineFromConfig(WorkerConfig{AgentDir: t.TempDir(), Script: fauxScript}, nil).(*AgentSessionEngine)
	if !ok {
		t.Fatal("faux script did not select the agent engine")
	}
	if fauxEngine.config.FauxScript == nil || *fauxEngine.config.FauxScript != string(fauxScript) {
		t.Fatalf("agent engine faux script = %v, want %s", fauxEngine.config.FauxScript, fauxScript)
	}

	scripted, ok := workerEngineFromConfig(WorkerConfig{Script: json.RawMessage(`{"responses":["hello"]}`)}, nil).(*ScriptedEngine)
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
