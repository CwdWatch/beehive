package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corepkg "github.com/csmoke66/beehive/internal/core"
)

type stalledStreamFixture struct {
	SessionEngine
	resume <-chan struct{}
}

func (e stalledStreamFixture) RunPrompt(ctx context.Context, _ PromptRequest, emit func(EngineEvent) bool) error {
	event := EngineEvent{Type: "assistant_update", Payload: json.RawMessage(`{"message":{"role":"assistant","content":[]},"streamEvent":{"type":"text_delta","delta":"first chunk"}}`)}
	if !emit(event) {
		return fmt.Errorf("stream update rejected")
	}
	select {
	case <-e.resume:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestWorkerFlushesStreamWhileProviderIsWaiting(t *testing.T) {
	resume := make(chan struct{})
	w := NewWorker(WorkerConfig{AgentDir: t.TempDir(), ActiveSessionID: "stream"}, stalledStreamFixture{resume: resume})
	setCreatedForTest(w)
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()
	defer close(resume)
	events, _, unsubscribe := w.Events.SubscribeFrom()
	defer unsubscribe()
	if reply := w.HandlePrompt(json.RawMessage(`{"message":"fixture"}`), false); !reply.Success {
		t.Fatal(responseError(reply))
	}
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	for {
		select {
		case frame := <-events:
			var reply struct {
				Event struct {
					Type                  string `json:"type"`
					AssistantMessageEvent struct {
						Delta string `json:"delta"`
					} `json:"assistantMessageEvent"`
				} `json:"event"`
			}
			if err := json.Unmarshal(frame.Payload, &reply); err != nil {
				t.Fatal(err)
			}
			if reply.Event.Type == "message_update" {
				if got := reply.Event.AssistantMessageEvent.Delta; got != "first chunk" {
					t.Fatalf("delta = %q", got)
				}
				return
			}
		case <-deadline.C:
			t.Fatal("delta not delivered while provider was waiting")
		}
	}
}

type turnEventHooks struct {
	SessionEngine
	progressClears  int
	turnCompletions int
}

func (e *turnEventHooks) ClearProgressNote() { e.progressClears++ }
func (e *turnEventHooks) OnTurnDone()        { e.turnCompletions++ }

func TestOldTurnEventCannotConsumeReplacementMailbox(t *testing.T) {
	t.Setenv(AgentDirEnv, t.TempDir())
	oldStore := NewSessionFile(t.TempDir(), nil, 0)
	oldStore.Path = filepath.Join(t.TempDir(), "old.jsonl")
	if err := oldStore.Rewrite(); err != nil {
		t.Fatal(err)
	}
	newStore := NewSessionFile(t.TempDir(), nil, 0)
	newStore.Path = filepath.Join(t.TempDir(), "new.jsonl")
	if err := newStore.Rewrite(); err != nil {
		t.Fatal(err)
	}
	oldMailbox, err := openTestMailbox(filepath.Join(t.TempDir(), "old-mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer oldMailbox.Close()
	newMailbox, err := openTestMailbox(filepath.Join(t.TempDir(), "new-mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer newMailbox.Close()
	for _, mailbox := range []*corepkg.Mailbox{oldMailbox, newMailbox} {
		item := corepkg.Input{ID: "same-id", Kind: "queue", Text: "input"}
		if err := mailbox.Accept(&item); err != nil {
			t.Fatal(err)
		}
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	worker.Core.Store, worker.Core.Generation = oldStore, "old-generation"
	worker.mailbox = oldMailbox
	setCreatedForTest(worker)
	sink := newWorkerTurnEventSink(worker, []QueuedItem{{InputID: "same-id", Message: "input"}}, LaneSteering)
	message := json.RawMessage(`{"role":"user","content":[{"type":"text","text":"input"}],"timestamp":1}`)
	if _, err := oldStore.PersistEntry("message", map[string]json.RawMessage{"message": message, "inputId": json.RawMessage(`"same-id"`)}, NowISO()); err != nil {
		t.Fatal(err)
	}
	worker.recoveryMu.Lock()
	worker.mutateCoreForTest(t, func(c *SessionCore) {
		c.Store, c.Generation = newStore, "new-generation"
	})
	worker.mailbox = newMailbox
	worker.recoveryMu.Unlock()
	event, err := EngineEventValue("user_message", map[string]any{"message": message})
	if err != nil {
		t.Fatal(err)
	}
	if sink.Emit(event) {
		t.Fatal("old turn event was accepted after replacement")
	}
	if len(newMailbox.Pending()) != 1 || len(newStore.Entries) != 0 {
		t.Fatalf("replacement session was changed: pending=%+v entries=%+v", newMailbox.Pending(), newStore.Entries)
	}
}

func TestTurnFailsWhenInputTranscriptCannotBePersisted(t *testing.T) {
	dir := t.TempDir()
	path := seedTranscript(t, dir, "session", `{"type":"session","version":3,"id":"session","timestamp":"2026-01-01T00:00:00Z","cwd":"/tmp"}`, "")
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	blockedHome := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blockedHome, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(AgentDirEnv, blockedHome)
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.Store = store
	sink := newWorkerTurnEventSink(w, []QueuedItem{{Message: "hello"}}, LaneSteering)
	defer sink.coalescer.Close()
	if sink.Emit(EngineEvent{Type: "user_message", Payload: json.RawMessage(`{"message":{"role":"user","content":"hello"}}`)}) {
		t.Fatal("accepted unpersisted input")
	}
	if result := sink.Finish(nil); result.Kind != TurnFailed || result.Text == "" {
		t.Fatalf("persistence failure did not reach caller: %+v", result)
	}
}

func TestInboxDirectDeliveryDoesNotReplay(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		direct     bool
	}{
		{"full", "[inbox full] Delivering all 501 waiting messages directly:\n • report", true},
		{"high", "[inbox high] Delivering 1 high-priority messages directly:\n • report", true},
		{"preview", "[inbox] 1 new message; rlm.inbox.read()", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv(AgentDirEnv, dir)
			store := NewSessionFile(dir, nil, 0)
			store.Path = store.Header.ID
			if err := store.Rewrite(); err != nil {
				t.Fatal(err)
			}
			mailbox, _, _, err := openInputMailbox(store, nil, dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"live", "legacy"} {
				if err := mailbox.Accept(&corepkg.Input{ID: id, Kind: "inbox", Message: json.RawMessage(`{}`)}); err != nil {
					t.Fatal(err)
				}
			}
			w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
			w.mailbox, w.Core.Store = mailbox, store
			row := corepkg.CreateInboxNoticeRow(tc.text, "arrival", 1)
			if tc.direct {
				row = directInboxRow(tc.text, nil)
			}
			sink := newWorkerTurnEventSink(w, []QueuedItem{{InputIDs: []string{"live"}, CustomMessage: mustJSON(row)}}, LaneSteering)
			defer sink.coalescer.Close()
			if !sink.Emit(EngineEvent{Type: "custom_message", Payload: mustJSON(map[string]any{"message": row})}) {
				t.Fatal("inbox notice rejected")
			}
			if got := len(mailbox.Pending()); tc.direct && got != 1 || !tc.direct && got != 2 {
				t.Errorf("live delivery left %d pending inputs", got)
			}
			// An earlier build persisted the notice but only marked it notified.
			if err := mailbox.ConsumeMany([]string{"legacy"}); err != nil {
				t.Fatal(err)
			}
			if _, err := store.PersistEntry("custom_message", map[string]json.RawMessage{
				"customType": mustJSON("inbox_notice"), "details": mustJSON(map[string]string{"class": "arrival"}),
				"content": mustJSON(tc.text), "inputIds": mustJSON([]string{"legacy"}),
			}, NowISO()); err != nil {
				t.Fatal(err)
			}
			mailbox.Close()
			reopened, _, _, err := openInputMailbox(store, nil, dir)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			if got := len(reopened.Pending()); tc.direct && got != 0 || !tc.direct && got != 2 {
				t.Errorf("after reopen: %d pending inputs", got)
			}
		})
	}
}

func TestInboxReadSettlesOnlyReadingToolCall(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(AgentDirEnv, dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = store.Header.ID
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	mailbox, err := openTestMailbox(filepath.Join(dir, "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	input := corepkg.Input{ID: "read-by-second", Kind: "inbox", Message: json.RawMessage(`{}`)}
	if err := mailbox.Accept(&input); err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.mailbox, w.Core.Store = mailbox, store
	w.inboxReadIDs = map[string]string{input.ID: "second"}
	sink := newWorkerTurnEventSink(w, nil, LaneSteering)
	defer sink.coalescer.Close()
	first := EngineEvent{Type: "tool_result_message", Payload: json.RawMessage(`{"message":{"role":"toolResult","toolName":"python_repl","toolCallId":"first","content":[{"type":"text","text":"first finished"}]}}`)}
	second := EngineEvent{Type: "tool_result_message", Payload: json.RawMessage(`{"message":{"role":"toolResult","toolName":"python_repl","toolCallId":"second","content":[{"type":"text","text":"second read"}]}}`)}
	if !sink.Emit(first) {
		t.Fatal("first tool result rejected")
	}
	if len(mailbox.Pending()) != 1 {
		t.Fatal("first tool result settled another call's inbox read")
	}
	if !sink.Emit(second) {
		t.Fatal("second tool result rejected")
	}
	if len(mailbox.Pending()) != 0 {
		t.Fatal("reading tool result did not settle its inbox read")
	}
}

func TestInboxReadIDsSettleOnlyWhenToolResultPersists(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(AgentDirEnv, dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = store.Header.ID
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	mailbox, err := openTestMailbox(filepath.Join(dir, "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	input := corepkg.Input{ID: "agent-read-id", Kind: "inbox", Message: json.RawMessage(`{}`)}
	if err := mailbox.Accept(&input); err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.mailbox, w.Core.Store = mailbox, store
	w.inboxReadIDs = map[string]string{input.ID: "reader"}
	sink := newWorkerTurnEventSink(w, nil, LaneSteering)
	defer sink.coalescer.Close()
	if !sink.Emit(EngineEvent{Type: "tool_result_message", Payload: json.RawMessage(`{"message":{"role":"toolResult","toolName":"python_repl","toolCallId":"reader","content":[{"type":"text","text":"read complete"}]}}`)}) {
		t.Fatal("tool result rejected")
	}
	if pending := mailbox.Pending(); len(pending) != 0 {
		t.Fatalf("read message still pending: %+v", pending)
	}
	var ids []string
	if err := json.Unmarshal(store.Entries[len(store.Entries)-1].Fields["inputIds"], &ids); err != nil || len(ids) != 1 || ids[0] != input.ID {
		t.Fatalf("tool result input IDs: %v, %v", ids, err)
	}
}

func TestTurnEventsPublishActionPhasesWithRows(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.ActiveAction = mustJSON(SessionActionActive{Kind: "prompt", Phase: "pending"})
	events := w.Events.Subscribe()
	sink := newWorkerTurnEventSink(w, []QueuedItem{{}}, LaneSteering)
	defer sink.coalescer.Close()
	for _, event := range []EngineEvent{
		{Type: "user_message", Payload: json.RawMessage(`{"message":{"role":"user","content":"hello"}}`)},
		{Type: "model_change", Payload: json.RawMessage(`{"provider":"p","modelId":"m"}`)},
		{Type: "assistant_update", Payload: json.RawMessage(`{"message":{"wire":{"role":"assistant","content":[]}},"streamEvent":{"type":"text_delta","delta":"hi"}}`)},
	} {
		if !sink.Emit(event) {
			t.Fatalf("%s rejected", event.Type)
		}
	}
	want := []struct{ kind, phase string }{
		{"message_start", ""}, {"message_end", ""}, {"session_action_update", "committing"},
		{"message_update", ""}, {"session_action_update", "running"},
	}
	for _, expected := range want {
		select {
		case frame := <-events:
			var envelope struct {
				Event struct {
					Type    string `json:"type"`
					Actions struct {
						Active *SessionActionActive `json:"active"`
					} `json:"actions"`
				} `json:"event"`
			}
			if err := json.Unmarshal(frame.Payload, &envelope); err != nil {
				t.Fatal(err)
			}
			phase := ""
			if envelope.Event.Actions.Active != nil {
				phase = envelope.Event.Actions.Active.Phase
			}
			if envelope.Event.Type != expected.kind || phase != expected.phase {
				t.Fatalf("got %s phase %q; want %s phase %q", envelope.Event.Type, phase, expected.kind, expected.phase)
			}
		case <-time.After(time.Second):
			t.Fatalf("missing %s", expected.kind)
		}
	}
}

func TestTurnEndHooksRunBeforeAbortGate(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.AbortRequested = true
	w.Core.SuppressAbortedRow = true
	engine := &turnEventHooks{}
	w.Engine = engine
	sink := newWorkerTurnEventSink(w, nil, LaneSteering)
	if sink.Emit(EngineEvent{Type: "agent_end", Payload: json.RawMessage(`{"messages":[]}`)}) {
		t.Fatal("aborted agent_end passed the gate")
	}
	if sink.Emit(EngineEvent{Type: "done", Payload: json.RawMessage(`{}`)}) {
		t.Fatal("aborted done passed the gate")
	}
	if engine.progressClears != 1 || engine.turnCompletions != 1 {
		t.Fatalf("pre-gate hooks = clears:%d done:%d", engine.progressClears, engine.turnCompletions)
	}
}

func TestProviderBlockRouteWithoutTargetEmitsStatus(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	events := w.Events.Subscribe()
	sink := newWorkerTurnEventSink(w, nil, LaneSteering)
	if !sink.Emit(EngineEvent{Type: "provider_block_route", Payload: json.RawMessage(`{"target":null,"diagnostic":"refusal"}`)}) {
		t.Fatal("provider block route was rejected")
	}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for {
		select {
		case frame, ok := <-events:
			if !ok {
				t.Fatal("event stream closed before route status")
			}
			var envelope struct {
				Event struct {
					Message struct {
						CustomType string `json:"customType"`
						Details    struct {
							Severity      string `json:"severity"`
							TargetSession any    `json:"targetSession"`
						} `json:"details"`
					} `json:"message"`
				} `json:"event"`
			}
			if err := json.Unmarshal(frame.Payload, &envelope); err != nil {
				t.Fatalf("decode event payload: %v", err)
			}
			if envelope.Event.Message.CustomType != "provider-block-route-status" {
				continue
			}
			if envelope.Event.Message.Details.Severity != "error" || envelope.Event.Message.Details.TargetSession != nil {
				t.Fatalf("unexpected route status: %+v", envelope.Event.Message.Details)
			}
			settle := sink.Finish(nil)
			sink.CloseRunBoundary(settle, false)
			return
		case <-timer.C:
			t.Fatal("route status was not emitted")
		}
	}
}

func TestProjectedAbortGatingAndFrames(t *testing.T) {
	aborted := json.RawMessage(`{"role":"assistant","stopReason":"aborted"}`)
	if !isAbortedProjectedRow(engineEventProjection{Kind: "assistant_message", Message: aborted}) {
		t.Fatal("aborted assistant row not recognized")
	}
	if !isAbortSettleProjection(engineEventProjection{Kind: "tool_execution_end"}) {
		t.Fatal("tool settle must pass abort gate")
	}
	frames := eventFrames(engineEventProjection{Kind: "custom_message", Message: json.RawMessage(`{"role":"custom"}`)})
	if len(frames) != 2 {
		t.Fatalf("got %d frames", len(frames))
	}
	var first, second map[string]json.RawMessage
	_ = json.Unmarshal(frames[0], &first)
	_ = json.Unmarshal(frames[1], &second)
	if string(first["type"]) != `"message_start"` || string(second["type"]) != `"message_end"` {
		t.Fatalf("unexpected frames: %s %s", frames[0], frames[1])
	}
}

func TestCompactionLifecycleEventsPassAbortGate(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	w.Core.AbortRequested, w.Core.TurnCancelled, w.Core.SuppressAbortedRow = true, true, true
	w.Core.Compacting = true
	sink := newWorkerTurnEventSink(w, nil, LaneSteering)
	defer sink.coalescer.Close()
	events := []EngineEvent{
		{Type: "compaction_start", Payload: mustJSON(CompactionStartEvent("manual", nil))},
		{Type: "custom_message", Payload: mustJSON(map[string]any{"message": map[string]any{"customType": "kernel"}})},
		{Type: "compaction_end", Payload: mustJSON(map[string]any{"type": "compaction_end", "reason": "manual"})},
	}
	for _, event := range events {
		if !sink.Emit(event) {
			t.Fatalf("compaction event %s did not pass abort gate", event.Type)
		}
	}
}

func TestCompactionStartAndEndEventsProduceFrames(t *testing.T) {
	for _, kind := range []string{"compaction_start", "compaction_end"} {
		frames := eventFrames(engineEventProjection{Kind: kind, Fields: map[string]json.RawMessage{"reason": json.RawMessage(`"manual"`)}})
		if len(frames) != 1 {
			t.Fatalf("%s produced %d frames", kind, len(frames))
		}
		var frame map[string]json.RawMessage
		if err := json.Unmarshal(frames[0], &frame); err != nil {
			t.Fatal(err)
		}
		if rawStringValue(frame["type"]) != kind || rawStringValue(frame["reason"]) != "manual" {
			t.Fatalf("unexpected %s frame: %s", kind, frames[0])
		}
	}
}

func TestWorkerTurnEventSinkFinishClosesOpenRun(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	events := w.Events.Subscribe()
	sink := newWorkerTurnEventSink(w, nil, LaneSteering)
	settle := sink.Finish(nil)
	if settle.Kind != TurnCompleted {
		t.Fatalf("settle = %#v", settle)
	}
	sink.CloseRunBoundary(settle, false)
	seen := map[string]bool{}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for !seen["agent_end"] || !seen["turn_end"] {
		select {
		case frame, ok := <-events:
			if !ok {
				t.Fatal("event stream closed before boundary frames")
			}
			var envelope struct {
				Event struct {
					Type string `json:"type"`
				} `json:"event"`
			}
			if err := json.Unmarshal(frame.Payload, &envelope); err != nil {
				t.Fatalf("decode event payload: %v", err)
			}
			if envelope.Event.Type == "agent_end" || envelope.Event.Type == "turn_end" {
				seen[envelope.Event.Type] = true
			}
		case <-timer.C:
			t.Fatalf("missing boundary frames: %v", seen)
		}
	}
}

func TestWorkerTurnEventSinkAbortGateAndTurnSettle(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	events := w.Events.Subscribe()
	w.Core.AbortRequested, w.Core.TurnCancelled = true, true
	sink := newWorkerTurnEventSink(w, nil, LaneSteering)
	if sink.Emit(EngineEvent{Type: "assistant_message", Payload: json.RawMessage(`{"message":{"role":"assistant","stopReason":"end_turn"}}`)}) {
		t.Fatal("ordinary row passed abort gate")
	}
	if !sink.Emit(EngineEvent{Type: "agent_end", Payload: json.RawMessage(`{"messages":[{"role":"assistant","stopReason":"aborted"}],"aborted":true}`)}) {
		t.Fatal("aborted agent end did not pass")
	}
	settle := sink.Finish(nil)
	if settle.Kind != TurnAborted {
		t.Fatalf("settle = %#v", settle)
	}
	sink.CloseRunBoundary(settle, false)
	select {
	case frame := <-events:
		if len(frame.Payload) == 0 {
			t.Fatal("empty event payload")
		}
	case <-time.After(time.Second):
		t.Fatal("expected terminal session event")
	}
}

func TestPersistCompactionFallbackAndClockReset(t *testing.T) {
	dir := t.TempDir()
	path := seedTranscript(t, dir, "session", `{"type":"session","version":3,"id":"session","timestamp":"2026-01-01T00:00:00Z","cwd":"/tmp"}`, "")
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	firstMessageID, err := store.PersistEntry("message", map[string]json.RawMessage{"message": json.RawMessage(`{"role":"user","content":"hello"}`)}, NowISO())
	if err != nil {
		t.Fatal(err)
	}
	core := NewSessionCore("session")
	core.Store = store
	core.CWD = dir
	core.CompactionActiveMS = 120
	oldEpoch := "old"
	core.CompactionEpoch = &oldEpoch
	event := engineEventProjection{Kind: "compaction", Fields: map[string]json.RawMessage{
		"entry":              json.RawMessage(`null`),
		"result":             json.RawMessage(`{"summary":"short","tokensBefore":42,"details":{"readFiles":["a"]}}`),
		"customInstructions": json.RawMessage(`"rewrite"`),
		"usage":              json.RawMessage(`{"inputTokens":8}`),
	}}
	if err := persistProjectedEvent(core, event, dir); err != nil {
		t.Fatal("compaction persistence was rejected")
	}
	entry := store.Entries[len(store.Entries)-1]
	if entry.Type != "compaction" || rawStringValue(entry.Fields["summary"]) != "short" || rawStringValue(entry.Fields["firstKeptEntryId"]) != firstMessageID {
		t.Fatalf("unexpected fallback compaction entry: %#v", entry)
	}
	if string(entry.Fields["details"]) != `{"readFiles":["a"]}` || rawStringValue(entry.Fields["customInstructions"]) != "rewrite" || len(entry.Fields["usage"]) == 0 {
		t.Fatalf("fallback fields were not preserved: %#v", entry.Fields)
	}
	transcripts, err := corepkg.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	lines, _, err := transcripts.Lines(context.Background(), path, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantSuffix := `,"summary":"short","firstKeptEntryId":"` + firstMessageID + `","tokensBefore":42,"details":{"readFiles":["a"]},"fromHook":false,"customInstructions":"rewrite","usage":{"inputTokens":8}}`
	if !strings.HasSuffix(lines[len(lines)-1], wantSuffix) {
		t.Fatalf("compaction fields not written in Rust order:\n%s", lines)
	}
	if core.CompactionEpoch == nil || *core.CompactionEpoch != entry.ID || core.CompactionActiveMS != 0 {
		t.Fatalf("compaction clock was not reset: epoch=%v activeMS=%d", core.CompactionEpoch, core.CompactionActiveMS)
	}

	noStore := NewSessionCore("session")
	noStore.CompactionActiveMS = 55
	noStore.CompactionEpoch = &oldEpoch
	if persistProjectedEvent(noStore, event, dir) != nil || noStore.CompactionEpoch != nil || noStore.CompactionActiveMS != 0 {
		t.Fatalf("missing store did not clear compaction clock: %#v", noStore)
	}
}

func TestTurnEventWaitsForSessionLoop(t *testing.T) {
	w := NewWorker(WorkerConfig{}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	loop := newSessionLoop(ctx, w.Core)
	w.sessionMu.Lock()
	w.sessionLoop, w.sessionRefs = loop, 1
	w.sessionMu.Unlock()
	entered, unblock := make(chan struct{}), make(chan struct{})
	barrier := make(chan error, 1)
	go func() {
		barrier <- loop.Do(context.Background(), func(*SessionCore) error { close(entered); <-unblock; return nil })
	}()
	<-entered
	sink := newWorkerTurnEventSink(w, nil, LaneSteering)
	done := make(chan bool, 1)
	go func() { done <- sink.Emit(EngineEvent{Type: "agent_start", Payload: json.RawMessage(`{}`)}) }()
	var early, accepted bool
	select {
	case accepted = <-done:
		early = true
	case <-time.After(200 * time.Millisecond):
	}
	close(unblock)
	if err := <-barrier; err != nil {
		t.Fatal(err)
	}
	if !early {
		accepted = <-done
	}
	cancel()
	<-loop.stopped
	if early {
		t.Fatal("turn event bypassed the session loop")
	}
	if !accepted {
		t.Fatal("turn event rejected")
	}
}
