package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestRLMMaxDepthStatusDoesNotWaitForEngineStateLock(t *testing.T) {
	engine := &AgentSessionEngine{}
	engine.SetRLMMaxDepth(7, false)
	done := make(chan map[string]any, 1)
	engine.stateMu.Lock()
	go func() { done <- engine.RLMMaxDepthStatus() }()
	var got map[string]any
	var ready bool
	select {
	case got = <-done:
		ready = true
	case <-time.After(2 * time.Second):
	}
	engine.stateMu.Unlock()
	if !ready {
		<-done
		t.Fatal("max-depth status waited for stateMu")
	}
	want := map[string]any{"maxDepth": uint32(7), "source": "chat"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("status = %v, want %v", got, want)
	}
	got["source"] = "changed"
	if next := engine.RLMMaxDepthStatus(); !reflect.DeepEqual(next, want) {
		t.Fatalf("status aliases previous response: %v", next)
	}
}

func TestRLMMaxDepthGlobalSettingsThroughCommand(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"rlmMaxDepth":2,"defaultProvider":"example"}`), 0600); err != nil {
		t.Fatal(err)
	}
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: t.TempDir(), AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active", AgentDir: dir}, engine)
	setCreatedForTest(worker)
	cases := []struct {
		raw   string
		saved bool
		depth float64
	}{
		{`{"type":"set_rlm_max_depth","activeSessionId":"active","maxDepth":3}`, false, 2},
		{`{"type":"set_rlm_max_depth","activeSessionId":"active","maxDepth":4,"global":false}`, false, 2},
		{`{"type":"set_rlm_max_depth","activeSessionId":"active","maxDepth":5,"global":true}`, true, 5},
	}
	for _, tc := range cases {
		var cmd types.DaemonCommand
		if err := json.Unmarshal([]byte(tc.raw), &cmd); err != nil {
			t.Fatal(err)
		}
		projected, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		response := worker.DispatchCommand(context.Background(), cmd.Type, projected)
		if !response.Success {
			t.Fatalf("%s: %v", tc.raw, response.Error)
		}
		var input map[string]any
		if err := json.Unmarshal([]byte(tc.raw), &input); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"maxDepth": uint64(input["maxDepth"].(float64)), "source": "chat", "globalSaved": tc.saved}
		if !reflect.DeepEqual(response.Data, want) {
			t.Fatalf("%s: got %#v, want %#v", tc.raw, response.Data, want)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var settings map[string]any
		if err := json.Unmarshal(data, &settings); err != nil {
			t.Fatal(err)
		}
		wantSettings := map[string]any{"rlmMaxDepth": tc.depth, "defaultProvider": "example"}
		if !reflect.DeepEqual(settings, wantSettings) {
			t.Fatalf("%s: settings %#v, want %#v", tc.raw, settings, wantSettings)
		}
	}
	newEngine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: t.TempDir(), AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := newEngine.ConfigureRLMIdentity(RlmSessionIdentity{}); err != nil {
		t.Fatal(err)
	}
	if got, want := newEngine.RLMMaxDepthStatus(), map[string]any{"maxDepth": uint32(5), "source": "global"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("new session: got %#v, want %#v", got, want)
	}
}

func TestRLMMaxDepthSurvivesWorkerRestart(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	path := "session-1"
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Create(context.Background(), path, `{"type":"session","version":3,"id":"session-1","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/tmp"}`); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.ConfigureRLMIdentity(RlmSessionIdentity{SessionFile: &path}); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active", AgentDir: dir}, engine)
	setCreatedForTest(worker)
	worker.Core.Store = store
	worker.installWorkerEngineWiring(engine)
	response := worker.DispatchCommand(context.Background(), "set_rlm_max_depth", json.RawMessage(`{"maxDepth":7}`))
	if !response.Success {
		t.Fatalf("set depth: %v", response.Error)
	}
	reopened, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.ConfigureRLMIdentity(RlmSessionIdentity{SessionFile: &path}); err != nil {
		t.Fatal(err)
	}
	if got, want := reopened.RLMMaxDepthStatus(), map[string]any{"maxDepth": uint32(7), "source": "chat"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("reopened: got %#v, want %#v", got, want)
	}
}
