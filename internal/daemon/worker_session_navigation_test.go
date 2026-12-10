package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSwitchSessionRejectsEmptyCWDOverrideBeforeTeardown(t *testing.T) {
	dir := t.TempDir()
	target := NewSessionFile(dir, nil, 0)
	target.Path = filepath.Join(dir, "target.jsonl")
	if err := target.Rewrite(); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{AgentDir: dir}, &ScriptedEngine{})
	current := NewSessionFile(dir, nil, 0)
	worker.Core.Store, worker.Core.CWD = current, dir
	setCreatedForTest(worker)
	payload, err := json.Marshal(map[string]string{"sessionPath": target.Path, "cwdOverride": ""})
	if err != nil {
		t.Fatal(err)
	}
	reply := worker.HandleSwitchSession(context.Background(), payload)
	if reply.Success || reply.ErrorInfo == nil || reply.ErrorInfo.Code != "missing_session_cwd" {
		t.Fatalf("response = %s", marshalDaemonResponse(reply))
	}
	if worker.Core.Store != current || worker.Core.CWD != dir {
		t.Fatal("failed preparation changed the active session")
	}
}

func TestContextTreeWindowPreservesEmptyLeafSelection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	data := `{"type":"session","id":"s","timestamp":"t","cwd":"/"}
{"type":"message","id":"","timestamp":"t","message":{"role":"assistant","content":[],"usage":{"input":20,"totalTokens":20}}}
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		leaf  *string
		input uint64
	}{
		{name: "cleared", input: 0},
		{name: "empty ID", leaf: new(string), input: 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := OpenSessionFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.BranchTo(tc.leaf); err != nil {
				t.Fatal(err)
			}
			store.SetWindowView(SessionWindowView{LoadedEntries: 1})
			worker := NewWorker(WorkerConfig{ActiveSessionID: "s"}, nil)
			worker.Engine = &AgentSessionEngine{config: AgentEngineConfig{FauxScript: new(`{"responses":["ok"]}`)}, modelSelection: &ModelSelectionState{}}
			worker.Core.Store = store
			setCreatedForTest(worker)
			response := worker.HandleGetContextTree()
			if !response.Success {
				t.Fatalf("context tree failed: %#v", response)
			}
			usage := response.Data.(map[string]any)["contextUsage"].(contextUsageWire)
			if usage["tokens"] != tc.input {
				t.Fatalf("context usage = %#v, want tokens %d", usage, tc.input)
			}
			if tc.name == "cleared" {
				encoded := string(marshalDaemonResponse(response))
				want := `"contextUsage":{"tokens":0,"contextWindow":128000,"percent":0.0}`
				if !strings.Contains(encoded, want) {
					t.Fatalf("context usage wire = %s, want %s", encoded, want)
				}
			}
		})
	}
}
