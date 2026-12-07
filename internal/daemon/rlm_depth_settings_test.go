package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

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
	worker.Core.Created = true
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
}
