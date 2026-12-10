package daemon

import (
	"context"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/core"
	"testing"
	"time"
)

type promptCompactEngine struct {
	*ScriptedEngine
	called       bool
	instructions *string
}

func (e *promptCompactEngine) RunCompaction(_ context.Context, req CompactionRequest) (CompactionOutcome, error) {
	e.called = true
	e.instructions = req.CustomInstructions
	return CompactionOutcome{Kind: "skipped", Message: "nothing to compact"}, nil
}
func TestTypedCompactRunsAtQueueBoundary(t *testing.T) {
	base, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	engine := &promptCompactEngine{ScriptedEngine: base}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	setCreatedForTest(w)
	w.Core.Busy = true
	var sink *WorkerTurnEventSink
	w.executeTurn(context.Background(), LaneFollowUp, []QueuedItem{{Message: "/compact focus"}}, &sink)
	if sink != nil {
		sink.coalescer.Close()
	}
	if !engine.called || engine.instructions == nil || *engine.instructions != "focus" {
		t.Fatalf("compaction not called with instructions: %+v", engine)
	}
	if w.Core.QueuedInputSuspended {
		t.Fatal("typed compaction suspended queued input")
	}
}

// The command remains a queue-owned operation: later input must wait for its
// compaction, and then run without an explicit queue resume.
type blockingCompactEngine struct {
	*ScriptedEngine
	started  chan *string
	release  chan struct{}
	prompted chan string
}

func (e *blockingCompactEngine) RunCompaction(ctx context.Context, req CompactionRequest) (CompactionOutcome, error) {
	e.started <- req.CustomInstructions
	select {
	case <-e.release:
	case <-ctx.Done():
		return CompactionOutcome{}, ctx.Err()
	}
	return CompactionOutcome{Kind: "compacted", Run: &CompactionRun{
		Result: json.RawMessage(`{"summary":"short","firstKeptEntryId":"first","tokensBefore":20}`),
		Entry:  json.RawMessage(`{"summary":"short","firstKeptEntryId":"first","tokensBefore":20,"customInstructions":"focus"}`),
	}}, nil
}
func (e *blockingCompactEngine) RunPrompt(_ context.Context, req PromptRequest, _ func(EngineEvent) bool) error {
	e.prompted <- req.Message
	return nil
}
func TestTypedCompactPromptAndWaitPreservesFollowingQueue(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	transcripts, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Create(context.Background(), "session", `{"type":"session","version":3,"id":"session","timestamp":"2026-01-01T00:00:00Z","cwd":"/tmp"}`); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionTranscript(transcripts, "session")
	if err != nil {
		t.Fatal(err)
	}
	base, err := NewScriptedEngine(json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	engine := &blockingCompactEngine{ScriptedEngine: base, started: make(chan *string, 1), release: make(chan struct{}), prompted: make(chan string, 1)}
	w := NewWorker(WorkerConfig{ActiveSessionID: "session", AgentDir: dir}, engine)
	setCreatedForTest(w)
	w.Core.Store = store
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Stop)
	released := false
	defer func() {
		if !released {
			close(engine.release)
		}
	}()
	done := make(chan DaemonResponse, 1)
	go func() { done <- w.HandlePrompt(json.RawMessage(`{"message":"/compact focus"}`), true) }()
	select {
	case instructions := <-engine.started:
		if instructions == nil || *instructions != "focus" {
			t.Fatalf("instructions = %v", instructions)
		}
	case <-time.After(time.Second):
		t.Fatal("compaction did not start")
	}
	if response := w.HandlePrompt(json.RawMessage(`{"message":"later","streamingBehavior":"followUp"}`), false); !response.Success {
		t.Fatalf("enqueue: %+v", response)
	}
	select {
	case got := <-engine.prompted:
		t.Fatalf("prompt ran before compaction: %q", got)
	default:
	}
	close(engine.release)
	released = true
	select {
	case result := <-done:
		if !result.Success {
			t.Fatalf("compact prompt: %+v", result)
		}
	case <-time.After(time.Second):
		t.Fatal("compact prompt did not finish")
	}
	select {
	case got := <-engine.prompted:
		if got != "later" {
			t.Fatalf("prompt = %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("following prompt remained queued")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := w.WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range store.Entries {
		if entry.Type == "compaction" {
			raw, err := json.Marshal(entry)
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Summary            string `json:"summary"`
				CustomInstructions string `json:"customInstructions"`
			}
			if err := json.Unmarshal(raw, &got); err != nil || got.Summary != "short" || got.CustomInstructions != "focus" {
				t.Fatalf("persisted compaction = %s (error %v)", raw, err)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("compaction entry not persisted")
	}
}
