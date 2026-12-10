package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestNavigationReadersDoNotWaitForBusySessionLoop(t *testing.T) {
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	store.AppendMessage(json.RawMessage(`{"role":"user","content":"hello"}`), "2026-01-01T00:00:00.000Z")
	worker := NewWorker(WorkerConfig{}, nil)
	worker.mutateCoreForTest(t, func(session *SessionCore) {
		session.Store, session.CWD = store, dir
		session.Created = true
	})
	jsonPayload, _ := json.Marshal(map[string]string{"outputPath": filepath.Join(dir, "snapshot.jsonl")})
	htmlPayload, _ := json.Marshal(map[string]string{"outputPath": filepath.Join(dir, "snapshot.html")})
	type results struct{ tree, jsonl, html DaemonResponse }
	done := make(chan results, 1)
	release := worker.holdSessionLoopForTest(t)
	go func() {
		done <- results{worker.HandleGetContextTree(), worker.HandleExportJSONL(jsonPayload), worker.HandleExportHTML(context.Background(), htmlPayload)}
	}()
	var got results
	var ready bool
	select {
	case got = <-done:
		ready = true
	case <-time.After(2 * time.Second):
	}
	release()
	if !ready {
		<-done
		t.Fatal("navigation readers waited for busy session loop")
	}
	if !got.tree.Success || !got.jsonl.Success || !got.html.Success {
		t.Fatalf("navigation readers: %+v", got)
	}
}

func TestNavigationExportOmitsUnconfirmedTail(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	store.AppendMessage(json.RawMessage(`{"role":"user","content":"not yet durable"}`), "2026-01-01T00:00:00.000Z")
	worker := NewWorker(WorkerConfig{}, nil)
	worker.mutateCoreForTest(t, func(session *SessionCore) {
		session.Store, session.CWD = store, dir
	})
	target := filepath.Join(dir, "export.jsonl")
	payload, _ := json.Marshal(map[string]string{"outputPath": target})
	if response := worker.HandleExportJSONL(payload); !response.Success {
		t.Fatal(responseError(response))
	}
	exported, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(exported), "not yet durable") {
		t.Fatal("export exposed unconfirmed transcript row")
	}
}

func TestSetSessionCWDWaitsForSessionLoop(t *testing.T) {
	dir := t.TempDir()
	worker := NewWorker(WorkerConfig{}, nil)
	worker.mutateCoreForTest(t, func(session *SessionCore) {
		session.Store = NewSessionFile(dir, nil, 0)
		session.Busy = true
		session.Created = true
	})
	ctx, cancel := context.WithCancel(context.Background())
	loop := newSessionLoop(ctx, worker.Core)
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	entered, unblock := make(chan struct{}), make(chan struct{})
	barrier := make(chan error, 1)
	go func() {
		barrier <- loop.Do(context.Background(), func(*SessionCore) error { close(entered); <-unblock; return nil })
	}()
	<-entered
	payload, _ := json.Marshal(map[string]string{"cwd": dir})
	done := make(chan DaemonResponse, 1)
	go func() { done <- worker.HandleSetSessionCWD(context.Background(), payload) }()
	var early bool
	var response DaemonResponse
	select {
	case response = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		response = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("cwd mutation bypassed the session loop")
	}
	if response.Success {
		t.Fatal("cwd change should reject a busy session")
	}
}

type forkReplacementProbe struct {
	*ScriptedEngine
	aborts atomic.Int32
}

func (e *forkReplacementProbe) AbortInFlightTurn() { e.aborts.Add(1) }

func TestPreparedForkRejectsReplacedSource(t *testing.T) {
	engine := &forkReplacementProbe{ScriptedEngine: &ScriptedEngine{}}
	worker := NewWorker(WorkerConfig{}, engine)
	old := NewSessionFile(t.TempDir(), nil, 0)
	current := NewSessionFile(t.TempDir(), nil, 0)
	worker.Core.Store = current
	setCreatedForTest(worker)
	target := &preparedReplacement{File: NewSessionFile(t.TempDir(), nil, 0), sourceStore: old}
	response := worker.runSessionReplacement(context.Background(), "fork", target)
	if response.Success || worker.coreSnapshot().storeSlot != &current.published || engine.aborts.Load() != 0 {
		t.Fatalf("stale fork disrupted current session: response=%+v aborts=%d", response, engine.aborts.Load())
	}
}

func TestSwitchSessionRejectsEmptyCWDOverrideBeforeTeardown(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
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
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(data), "\n")
	if err := transcripts.Replace(context.Background(), core.SessionIDFromRef(path), lines[0], lines[1:]); err != nil {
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
