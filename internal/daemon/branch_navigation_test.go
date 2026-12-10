package daemon

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestBranchReadPathsDoNotWaitForWorkerCoreLock(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	store.AppendMessage(json.RawMessage(`{"role":"user","content":"hello"}`), "2026-01-01T00:00:00.000Z")
	w := NewWorker(WorkerConfig{}, nil)
	w.mutateCoreForTest(t, func(c *SessionCore) { c.Store = store })
	type results struct{ tree, users DaemonResponse }
	want := results{w.HandleGetSessionTree(), w.HandleGetUserMessagesForForking()}
	if !want.tree.Success || !want.users.Success {
		t.Fatalf("baseline read: %+v", want)
	}
	done := make(chan results, 1)
	release := w.holdSessionLoopForTest(t)
	defer release()
	go func() { done <- results{w.HandleGetSessionTree(), w.HandleGetUserMessagesForForking()} }()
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
		t.Fatal("branch readers waited for the busy session loop")
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("branch reads = %+v, want %+v", got, want)
	}
	leaf := got.tree.Data.(map[string]any)["leafId"].(*string)
	original := *leaf
	*leaf = "changed"
	nextLeaf := w.HandleGetSessionTree().Data.(map[string]any)["leafId"].(*string)
	if *nextLeaf != original {
		t.Fatal("branch response aliases the published leaf")
	}
}

func TestNavigateTreeWaitsForSessionLoop(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	target := store.AppendMessage(json.RawMessage(`{"role":"user","content":"first"}`), "2026-01-01T00:00:00.000Z")
	store.AppendMessage(json.RawMessage(`{"role":"user","content":"second"}`), "2026-01-01T00:00:01.000Z")
	w := NewWorker(WorkerConfig{}, nil)
	w.mutateCoreForTest(t, func(c *SessionCore) { c.Store = store })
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
	payload, _ := json.Marshal(map[string]string{"targetId": target})
	done := make(chan DaemonResponse, 1)
	go func() { done <- w.HandleNavigateTree(context.Background(), payload) }()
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
		t.Fatal("navigation bypassed the session loop")
	}
	if !response.Success {
		t.Fatalf("navigation failed: %v", responseError(response))
	}
}

type blockedBranchSummaryEngine struct {
	SessionEngine
	entered chan struct{}
}

func (e *blockedBranchSummaryEngine) RunBranchSummary(ctx context.Context, _ BranchSummaryRequest) BranchSummaryOutcome {
	close(e.entered)
	<-ctx.Done()
	return BranchSummaryOutcome{Kind: "aborted"}
}

func TestBranchSummaryDoesNotBlockSessionLoop(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	target := store.AppendMessage(json.RawMessage(`{"role":"user","content":"first"}`), "2026-01-01T00:00:00.000Z")
	store.AppendMessage(json.RawMessage(`{"role":"user","content":"second"}`), "2026-01-01T00:00:01.000Z")
	engine := &blockedBranchSummaryEngine{entered: make(chan struct{})}
	w := NewWorker(WorkerConfig{}, engine)
	w.mutateCoreForTest(t, func(c *SessionCore) { c.Store = store })
	payload, _ := json.Marshal(map[string]any{"targetId": target, "summarize": true})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan DaemonResponse, 1)
	go func() { done <- w.HandleNavigateTree(ctx, payload) }()
	select {
	case <-engine.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("branch summary did not start")
	}
	loop, release := w.acquireSessionLoop()
	checked := make(chan error, 1)
	go func() { checked <- loop.Do(context.Background(), func(*SessionCore) error { return nil }) }()
	var early bool
	var err error
	select {
	case err = <-checked:
		early = true
	case <-time.After(2 * time.Second):
	}
	cancel()
	response := <-done
	if !early {
		err = <-checked
	}
	release()
	if !early {
		t.Fatal("branch summary blocked the session loop")
	}
	if err != nil || !response.Success {
		t.Fatalf("summary: loop=%v, response=%v", err, responseError(response))
	}
}

func TestBranchSummaryCancellationWaitsForSessionLoop(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	target := store.AppendMessage(json.RawMessage(`{"role":"user","content":"first"}`), NowISO())
	store.AppendMessage(json.RawMessage(`{"role":"user","content":"second"}`), NowISO())
	engine := &blockedBranchSummaryEngine{entered: make(chan struct{})}
	w := NewWorker(WorkerConfig{}, engine)
	w.mutateCoreForTest(t, func(c *SessionCore) { c.Store = store })
	installNavigationLoop(t, w)
	payload, _ := json.Marshal(map[string]any{"targetId": target, "summarize": true})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan DaemonResponse, 1)
	go func() { done <- w.HandleNavigateTree(ctx, payload) }()
	started := false
	select {
	case <-engine.entered:
		started = true
	case <-time.After(2 * time.Second):
	}
	release := w.holdSessionLoopForTest(t)
	defer release()
	aborted := make(chan struct{})
	go func() { w.AbortBranchSummary(); close(aborted) }()
	select {
	case <-aborted:
		t.Fatal("abort completed while session loop was held")
	default:
	}
	release()
	select {
	case <-aborted:
	case <-time.After(2 * time.Second):
		t.Fatal("abort did not finish after session loop was released")
	}
	if !started {
		t.Fatal("summary did not start")
	}
	response := <-done
	if !response.Success {
		t.Fatalf("navigation: %v", responseError(response))
	}
}

type replacementSummaryEngine struct {
	SessionEngine
	calls chan chan struct{}
}

func (e *replacementSummaryEngine) RunBranchSummary(ctx context.Context, _ BranchSummaryRequest) BranchSummaryOutcome {
	release := make(chan struct{})
	e.calls <- release
	select {
	case <-release:
	case <-ctx.Done():
	}
	return BranchSummaryOutcome{Kind: "aborted"}
}

func TestOldBranchSummaryDoesNotClearReplacementCancellation(t *testing.T) {
	newStore := func() (*SessionFile, string) {
		store := NewSessionFile(t.TempDir(), nil, 0)
		target := store.AppendMessage(json.RawMessage(`{"role":"user","content":"first"}`), NowISO())
		store.AppendMessage(json.RawMessage(`{"role":"user","content":"second"}`), NowISO())
		return store, target
	}
	store, target := newStore()
	engine := &replacementSummaryEngine{calls: make(chan chan struct{}, 2)}
	w := NewWorker(WorkerConfig{}, engine)
	w.mutateCoreForTest(t, func(c *SessionCore) { c.Store = store })
	loop := installNavigationLoop(t, w)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := func(target string) <-chan DaemonResponse {
		done := make(chan DaemonResponse, 1)
		payload, _ := json.Marshal(map[string]any{"targetId": target, "summarize": true})
		go func() { done <- w.HandleNavigateTree(ctx, payload) }()
		return done
	}
	oldDone := start(target)
	oldRelease := <-engine.calls
	replacement, nextTarget := newStore()
	if err := loop.Do(ctx, func(session *SessionCore) error { session.Store = replacement; return nil }); err != nil {
		t.Fatal(err)
	}
	newDone := start(nextTarget)
	<-engine.calls
	close(oldRelease)
	if response := <-oldDone; !response.Success {
		t.Fatalf("old summary: %v", responseError(response))
	}
	aborted := make(chan struct{})
	release := w.holdSessionLoopForTest(t)
	defer release()
	go func() { w.AbortBranchSummary(); close(aborted) }()
	select {
	case <-aborted:
		t.Fatal("abort completed while session loop was held")
	default:
	}
	release()
	select {
	case <-aborted:
	case <-time.After(2 * time.Second):
		t.Fatal("abort did not finish after session loop was released")
	}
	select {
	case response := <-newDone:
		if !response.Success {
			t.Fatalf("replacement summary: %v", responseError(response))
		}
	case <-time.After(2 * time.Second):
		cancel()
		<-newDone
		t.Fatal("old summary cleared replacement cancellation")
	}
}

func TestNavigateEmptyAnchorAfterClearingLeaf(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	path := "history"
	transcripts, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Create(context.Background(), path, `{"type":"session","id":"history","timestamp":"t","cwd":"/work"}`); err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Append(context.Background(), path, `{"type":"message","id":"","timestamp":"t","message":{"role":"assistant","content":"root"}}`); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"worker", "helper"} {
		t.Run(command, func(t *testing.T) {
			store, err := OpenSessionFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err = store.BranchTo(nil); err != nil {
				t.Fatal(err)
			}
			if command == "worker" {
				w := NewWorker(WorkerConfig{}, nil)
				w.Core.Store = store
				r := w.HandleNavigateTree(context.Background(), json.RawMessage(`{"targetId":""}`))
				if !r.Success {
					t.Fatal(responseError(r))
				}
				tree := w.HandleGetSessionTree()
				data, err := json.Marshal(tree)
				if err != nil || !strings.Contains(string(data), `"leafId":""`) {
					t.Fatalf("tree lost selected leaf: %s (%v)", data, err)
				}
			} else {
				if _, err := NavigateSessionTree(store, "", nil, "history", false, nil); err != nil {
					t.Fatal(err)
				}
			}
			if leaf := store.ActiveLeafID(); leaf == nil || *leaf != "" {
				t.Fatalf("empty anchor not selected: %v", leaf)
			}
		})
	}
}

func TestPrepareSessionForkAtMessageAndBeforeMessage(t *testing.T) {
	message := json.RawMessage(`{"role":"user","content":"continue from here"}`)
	store := &SessionFile{
		Header:  SessionHeader{ID: "source", CWD: "/tmp"},
		Entries: []SessionStoreEntry{{ID: "user-1", Type: "message", Fields: map[string]json.RawMessage{"message": message}}},
		byID:    map[string]int{"user-1": 0}, LeafID: "user-1",
	}
	before, text, err := PrepareSessionFork(store, "user-1", "before", "")
	if err != nil {
		t.Fatal(err)
	}
	if text == nil || *text != "continue from here" || len(before.Entries) != 0 {
		t.Fatalf("before-message fork = (%+v, %v), want empty branch and selected text", before, text)
	}
	at, text, err := PrepareSessionFork(store, "user-1", "at", "")
	if err != nil {
		t.Fatal(err)
	}
	if text != nil || len(at.Entries) != 1 || at.LeafID != "user-1" {
		t.Fatalf("at-message fork = (%+v, %v), want selected message as leaf and no replay text", at, text)
	}
	if len(store.Entries) != 1 || store.LeafID != "user-1" {
		t.Fatal("preparing a fork mutated the source store")
	}
}

func TestPrepareSessionForkStreamsOlderWindowedBranch(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = store.Header.ID
	const stamp = "2026-01-01T00:00:00.000Z"
	target := store.AppendMessage(json.RawMessage(`{"role":"user","content":"fork here"}`), stamp)
	later := store.AppendMessage(json.RawMessage(`{"role":"assistant","content":"not in fork"}`), stamp)
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	label := "bookmark"
	if _, err := store.AppendLabelChange(target, &label); err != nil {
		t.Fatal(err)
	}
	store.Entries, store.byID = store.Entries[1:], map[string]int{later: 0, store.LeafID: 1}
	store.SetWindowView(SessionWindowView{LoadedEntries: 2, RetainedIDs: map[string]bool{later: true, store.LeafID: true}})
	t.Cleanup(store.ClearWindowView)
	forked, _, err := PrepareSessionFork(store, target, "at", dir)
	if err != nil {
		t.Fatal(err)
	}
	labels := NewLabelState(forked.Entries)
	if len(forked.Entries) != 2 || forked.Entries[0].ID != target || labels.Labels[target] != label || len(store.Entries) != 2 {
		t.Fatalf("fork did not copy just the selected ancestry and its label: %#v", forked.Entries)
	}
}

func TestPrepareSessionForkBeforeRootWritesVersionedHeader(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := NewSessionFile(dir, nil, 2)
	store.Path = store.Header.ID
	root := store.AppendMessage(json.RawMessage(`{"role":"user","content":"root"}`), NowISO())
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	fork, _, err := PrepareSessionFork(store, root, "before", dir)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := OpenSessionFile(fork.Path)
	if err != nil {
		t.Fatal(err)
	}
	header := opened.Header
	if header.Version == nil || *header.Version != *store.Header.Version ||
		header.RLMDepth == nil || *header.RLMDepth != 2 ||
		header.ParentSession == nil || *header.ParentSession != store.Path || len(opened.Entries) != 0 {
		t.Fatalf("unexpected fork: header=%+v, entries=%v", header, opened.Entries)
	}
}

func TestPrepareSessionForkRejectsNonUserReplayTarget(t *testing.T) {
	store := &SessionFile{Header: SessionHeader{ID: "source"}, Entries: []SessionStoreEntry{{ID: "tool-1", Type: "tool_call"}}, byID: map[string]int{"tool-1": 0}, LeafID: "tool-1"}
	if _, _, err := PrepareSessionFork(store, "tool-1", "before", ""); err == nil {
		t.Fatal("a non-user entry cannot be forked by replaying its text")
	}
}

func TestCustomNavigationRestoresOnlyValidText(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		want          *string
	}{
		{name: "null", content: `null`},
		{name: "empty string", content: `""`, want: new("")},
		{name: "mixed blocks", content: `[{"type":"text","text":"kept"},42,{"type":"text","text":false}]`, want: new("kept")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, text := SessionNavigationPoint(SessionStoreEntry{Type: "custom_message", Fields: map[string]json.RawMessage{"content": json.RawMessage(tc.content)}})
			if (text == nil) != (tc.want == nil) || text != nil && *text != *tc.want {
				t.Fatalf("editor text: got %v, want %v", text, tc.want)
			}
		})
	}
}

func TestNavigateTreeRestoresSelectedBranchCompactionClock(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	selectedEpoch, abandonedEpoch := "selected", "abandoned"
	if _, err := store.PersistCompactionClock(41, &selectedEpoch); err != nil {
		t.Fatal(err)
	}
	target := store.AppendMessage(json.RawMessage(`{"role":"assistant","content":"target"}`), "2026-01-01T00:00:00.000Z")
	if _, err := store.PersistCompactionClock(92, &abandonedEpoch); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{}, nil)
	worker.Core.Store = store
	worker.Core.RestoreCompactionClock(92, &abandonedEpoch)
	request, _ := json.Marshal(map[string]string{"targetId": target})
	if response := worker.HandleNavigateTree(context.Background(), request); !response.Success {
		t.Fatal(responseError(response))
	}
	if clock := worker.Core.CompactionEpochID(); worker.Core.CompactionActiveMS != 41 || clock == nil || *clock != selectedEpoch {
		t.Fatalf("navigation retained abandoned branch clock: active=%d epoch=%v", worker.Core.CompactionActiveMS, clock)
	}
}

func TestNavigateTreeAnnouncesReloadedGoal(t *testing.T) {
	dir := t.TempDir()
	manager := core.NewSessionManager(dir)
	driver := core.NewGoalDriver()
	previous, err := driver.Start(manager, "old branch goal", nil)
	if err != nil {
		t.Fatal(err)
	}
	live := &core.SessionEngine{
		Session:    &core.AgentSession{Session: manager, CompactAutoRefine: &core.CompactAutoRefineState{}},
		GoalDriver: driver,
	}
	engine := &AgentSessionEngine{session: live, coreState: CoreSessionState{state: coreBuilt, handles: &BuiltHandles{PublishedGoal: &previous}}}
	engine.publishCoreStateLocked()
	worker := NewWorker(WorkerConfig{ActiveSessionID: "session"}, engine)
	store := NewSessionFile(dir, nil, 0)
	const stamp = "2026-01-01T00:00:00.000Z"
	target := store.AppendMessage(json.RawMessage(`{"role":"assistant","content":"other branch"}`), stamp)
	store.AppendMessage(json.RawMessage(`{"role":"user","content":"old branch"}`), stamp)
	worker.Core.Store = store
	events, _, unsubscribe := worker.Events.SubscribeFrom()
	defer unsubscribe()
	payload, _ := json.Marshal(map[string]string{"targetId": target})
	if response := worker.HandleNavigateTree(context.Background(), payload); !response.Success {
		t.Fatal(responseError(response))
	}
	select {
	case frame := <-events:
		var wire struct {
			Event struct {
				Type string          `json:"type"`
				Goal types.GoalState `json:"goal"`
			} `json:"event"`
		}
		if err := json.Unmarshal(frame.Payload, &wire); err != nil {
			t.Fatal(err)
		}
		if wire.Event.Type != "goal_update" || wire.Event.Goal.Status != types.GoalStatusIdle {
			t.Fatalf("expected the abandoned goal to clear: %s", frame.Payload)
		}
	case <-time.After(time.Second):
		t.Fatal("navigation did not announce the reloaded goal")
	}
}

func TestBranchSelectorsStreamEarlierWindowedEntries(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	store := NewSessionFile(dir, nil, 0)
	store.Path = store.Header.ID
	const stamp = "2026-01-01T00:00:00.000Z"
	older := store.AppendMessage(json.RawMessage(`{"role":"user","content":"older"}`), stamp)
	latest := store.AppendMessage(json.RawMessage(`{"role":"user","content":"latest"}`), stamp)
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	store.Entries, store.byID = store.Entries[1:], map[string]int{latest: 0}
	store.SetWindowView(SessionWindowView{LoadedEntries: 1, RetainedIDs: map[string]bool{latest: true}})
	t.Cleanup(store.ClearWindowView)
	worker := NewWorker(WorkerConfig{}, nil)
	worker.mutateCoreForTest(t, func(c *SessionCore) { c.Store = store })
	for key, response := range map[string]DaemonResponse{
		"flatNodes": worker.HandleGetSessionTree(),
		"messages":  worker.HandleGetUserMessagesForForking(),
	} {
		if !response.Success {
			t.Fatal(responseError(response))
		}
		rows := response.Data.(map[string]any)[key].([]json.RawMessage)
		if len(rows) != 2 || !strings.Contains(string(rows[0]), older) {
			t.Errorf("%s omitted earlier history: %s", key, rows)
		}
	}
	if len(store.Entries) != 1 || store.LeafID != latest {
		t.Fatal("branch selector expanded or changed the live history window")
	}
}

func TestBranchCommandsAddressEarlierWindowedEntries(t *testing.T) {
	for _, command := range []string{"navigate", "label"} {
		t.Run(command, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
			full := NewSessionFile(dir, nil, 0)
			full.Path = full.Header.ID
			const stamp = "2026-01-01T00:00:00.000Z"
			earlier := full.AppendMessage(json.RawMessage(`{"role":"user","content":"early"}`), stamp)
			later := full.AppendMessage(json.RawMessage(`{"role":"user","content":"late"}`), stamp)
			if err := full.Rewrite(); err != nil {
				t.Fatal(err)
			}
			window := NewSessionFile(dir, nil, 0)
			window.Path, window.Header, window.LeafID = full.Path, full.Header, later
			window.Entries, window.byID = full.Entries[1:], map[string]int{later: 0}
			window.SetWindowView(SessionWindowView{LoadedEntries: 1, RetainedIDs: map[string]bool{later: true}})
			t.Cleanup(window.ClearWindowView)
			worker := NewWorker(WorkerConfig{}, nil)
			worker.mutateCoreForTest(t, func(c *SessionCore) { c.Store = window })
			var response DaemonResponse
			switch command {
			case "navigate":
				request, _ := json.Marshal(map[string]string{"targetId": earlier})
				response = worker.HandleNavigateTree(context.Background(), request)
			case "label":
				request, _ := json.Marshal(map[string]string{"entryId": earlier, "label": "bookmark"})
				response = worker.HandleSetSessionEntryLabel(request)
			}
			if !response.Success {
				t.Fatal(responseError(response))
			}
			if _, ok := worker.Core.Store.Entry(earlier); !ok {
				t.Fatal("older row missing after branch operation")
			}
		})
	}
}

func TestNavigateTreeResumesQueuedWork(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	worker.Core.Store = &SessionFile{
		Header: SessionHeader{ID: "session"},
		Entries: []SessionStoreEntry{
			{ID: "first", Type: "assistant_message"},
			{ID: "second", Type: "assistant_message"},
		},
		byID:   map[string]int{"first": 0, "second": 1},
		LeafID: "second",
	}
	worker.Core.setQueue(LaneSteering, []QueuedItem{{}})
	stateChanged := worker.stateChanged

	response := worker.HandleNavigateTree(context.Background(), json.RawMessage(`{"targetId":"first"}`))
	if !response.Success {
		t.Fatalf("navigate_tree failed: %v", response.Error)
	}
	if worker.Core.QueuedInputSuspended {
		t.Fatal("navigation left queued input suspended")
	}
	if len(worker.Core.steeringItems()) != 1 {
		t.Fatal("navigation dropped queued steering input")
	}
	select {
	case <-stateChanged:
	default:
		t.Fatal("navigation did not wake the worker after releasing its queue pause")
	}
}
