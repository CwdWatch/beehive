package daemon

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

func TestActionUpdatesWaitForSessionLoop(t *testing.T) {
	for name, emit := range map[string]func(*Worker){"fresh": func(w *Worker) { w.emitActionUpdateFresh() }, "raw": func(w *Worker) { w.emitActionUpdateRaw(&SessionActionSnapshot{}) }} {
		t.Run(name, func(t *testing.T) {
			worker := NewWorker(WorkerConfig{}, nil)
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
			done := make(chan struct{})
			go func() { emit(worker); close(done) }()
			var early bool
			select {
			case <-done:
				early = true
			case <-time.After(200 * time.Millisecond):
			}
			close(unblock)
			if err := <-barrier; err != nil {
				t.Fatal(err)
			}
			if !early {
				<-done
			}
			cancel()
			<-loop.stopped
			if early {
				t.Fatal("action update bypassed session loop")
			}
		})
	}
}

func TestConnectionStateDefaultsThinkingLevel(t *testing.T) {
	got := (connectionModelDetails{}).capture(nil, nil)
	if got.thinkingLevel != "default" {
		t.Fatalf("thinking level = %q, want default", got.thinkingLevel)
	}
}

func TestCompactActionLabel(t *testing.T) {
	if got := compactActionLabel("  alpha\t beta\n"); got != "alpha beta" {
		t.Fatalf("got %q", got)
	}
	input := strings.Repeat("界", 157) + "   tail"
	got := compactActionLabel(input)
	if want := strings.Repeat("界", 157) + "..."; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSessionSnapshotUsesPreviewAndBothLanes(t *testing.T) {
	preview := "human label"
	core := NewSessionCore("active")
	core.setQueue(LaneSteering, []QueuedItem{{Message: "body", Preview: &preview}, {Message: "second"}})
	core.setQueue(LaneFollowUp, []QueuedItem{{Message: "later"}})
	got := sessionSnapshot(core)
	if got.QueuedCount != 3 || len(got.Steering) != 2 || got.Steering[0] != preview || got.Steering[1] != "second" || len(got.FollowUps) != 1 || got.FollowUps[0] != "later" {
		t.Fatalf("unexpected snapshot: %#v", got)
	}
}

func TestSessionSnapshotIncludesTypedQueueMetadataAndActiveAction(t *testing.T) {
	activeLabel := "working"
	core := NewSessionCore("active")
	core.setQueue(LaneSteering, []QueuedItem{
		{Message: "child", CustomMessage: rawJSON(map[string]string{"customType": RLMChildTerminalNoticeCustomType})},
		{Message: "internal", Policy: TurnInjected},
		{Message: "visible internal", Policy: TurnInjected, QueueVisible: true},
		{Message: "inbox", CustomMessage: rawJSON(map[string]string{"customType": types.InboxNoticeCustomType})},
		{Message: "user", Preview: &activeLabel},
	})
	core.setQueue(LaneFollowUp, []QueuedItem{
		{Message: "internal", Policy: TurnInjected},
		{Message: "inbox", CustomMessage: rawJSON(map[string]string{"customType": types.InboxNoticeCustomType})},
		{Message: "child", CustomMessage: rawJSON(map[string]string{"customType": RLMChildTerminalNoticeCustomType})},
	})
	core.ActiveAction = rawJSON(SessionActionActive{Kind: "tool", Phase: "running", Label: &activeLabel})

	got := sessionSnapshot(core)
	want := SessionActionSnapshot{
		QueuedCount: 8,
		Steering:    []string{"child", "internal", "visible internal", "inbox", activeLabel},
		FollowUps:   []string{"internal", "inbox", "child"},
		RlmChildStatus: QueueLaneIndices{
			Steering: []int{0}, FollowUp: []int{2},
		},
		InjectedPrompts: QueueLaneIndices{
			Steering: []int{1}, FollowUp: []int{0},
		},
		InboxNotice: QueueLaneIndices{
			Steering: []int{3}, FollowUp: []int{1},
		},
		Active: &SessionActionActive{Kind: "tool", Phase: "running", Label: &activeLabel},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("snapshot = %#v, want %#v", got, want)
	}
}

func TestConnectionStateCaptureKeepsQueueProjectionAtCapture(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.setQueue(LaneSteering, []QueuedItem{{Message: "first"}, {Message: "second"}})
	})
	_, captured := worker.connectionStateCapture()
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.mutateQueue(LaneSteering, func(items []QueuedItem) {
			items[0].Message = "changed"
			items[0], items[1] = items[1], items[0]
		})
	})
	if want := []string{"first", "second"}; !reflect.DeepEqual(captured.sessionActions.Steering, want) {
		t.Fatalf("captured steering = %v, want %v", captured.sessionActions.Steering, want)
	}
}

func TestHandleGetConnectionStateIncludesSessionAndNullHeartbeat(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active-session"}, nil)
	setCreatedForTest(worker)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.CWD = "/workspace"
	})
	if _, ok := worker.userBash.Claim(); !ok {
		t.Fatal("user bash claim failed")
	}
	defer worker.userBash.Release()

	response := worker.DispatchCommand(context.Background(), "get_connection_state", nil)
	if !response.Success {
		t.Fatalf("get connection state failed: %v", response.Error)
	}
	raw, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]json.RawMessage
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	var activeSessionID, cwd string
	var bashRunning bool
	if err := json.Unmarshal(state["activeSessionId"], &activeSessionID); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(state["cwd"], &cwd); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(state["isBashRunning"], &bashRunning); err != nil {
		t.Fatal(err)
	}
	if activeSessionID != "active-session" || cwd != "/workspace" || !bashRunning || string(state["heartbeat"]) != "null" {
		t.Fatalf("unexpected connection state: %s", raw)
	}
}

func TestEmitActionUpdateSuppressesUnchangedProjection(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	events := worker.Events.Subscribe()
	snapshot := SessionActionSnapshot{QueuedCount: 1, Steering: []string{"do this"}, FollowUps: []string{}}

	worker.emitActionUpdate(&snapshot)
	first := <-events
	if first.OutboundType != "session_event" {
		t.Fatalf("outbound type = %q", first.OutboundType)
	}
	var envelope struct {
		Event struct {
			Type string `json:"type"`
		} `json:"event"`
		Meta struct {
			Sequence uint64 `json:"sequence"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(first.Payload, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Event.Type != "session_action_update" || envelope.Meta.Sequence != 1 {
		t.Fatalf("unexpected first event: %s", first.Payload)
	}

	worker.emitActionUpdate(&snapshot)
	select {
	case duplicate := <-events:
		t.Fatalf("unchanged projection emitted duplicate: %s", duplicate.Payload)
	default:
	}

	changed := SessionActionSnapshot{QueuedCount: 1, Steering: []string{"changed"}, FollowUps: []string{}}
	worker.emitActionUpdate(&changed)
	second := <-events
	if err := json.Unmarshal(second.Payload, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Event.Type != "session_action_update" || envelope.Meta.Sequence != 2 {
		t.Fatalf("unexpected changed event: %s", second.Payload)
	}
}

func TestProjectSummaryStatus(t *testing.T) {
	lifecycle, activity, active := projectSummaryStatus(summaryProjection{Busy: true, HasRunningSubagents: true, HasQueued: true, MessageCount: 4})
	if lifecycle != "live" || activity != "working" || !active {
		t.Fatalf("got %q %q %v", lifecycle, activity, active)
	}
	lifecycle, activity, active = projectSummaryStatus(summaryProjection{HasRunningSubagents: true, MessageCount: 1})
	if lifecycle != "live" || activity != "working" || active {
		t.Fatalf("got %q %q %v", lifecycle, activity, active)
	}
}

func TestPublishedSessionSummaryCapturesLiveValues(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(worker)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.CWD = "/workspace"
	})
	if _, ok := worker.userBash.Claim(); !ok {
		t.Fatal("user bash claim failed")
	}
	defer worker.userBash.Release()

	captured, ok := worker.publishedSessionSummary()
	if !ok || captured.ID != "active" || captured.Cwd != "/workspace" {
		t.Fatalf("core summary = %#v", captured)
	}
	if captured.ThinkingLevel == nil || *captured.ThinkingLevel != "default" || captured.IsBashRunning == nil || !*captured.IsBashRunning {
		t.Fatalf("live summary inputs = %#v", captured)
	}
}

func TestFreshWorkerDoesNotEmitUnchangedEmptyActionSnapshot(t *testing.T) {
	worker := NewWorker(WorkerConfig{}, nil)
	before := worker.Events.CurrentSeq()
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		snapshot := sessionSnapshot(core)
		worker.emitActionUpdateLocked(&snapshot)
	})
	if after := worker.Events.CurrentSeq(); after != before {
		t.Fatalf("unchanged empty action snapshot emitted an event: sequence %d -> %d", before, after)
	}
}

func TestSummarySnapshotDoesNotAliasMutableCore(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	parent := "parent"
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created = true
		core.ParentSessionID = &parent
		core.setQueue(LaneSteering, []QueuedItem{{Message: "original"}})
	})
	snapshot, ok := w.publishedSessionSummary()
	if !ok {
		t.Fatal("summary not available")
	}
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.mutateQueue(LaneSteering, func(items []QueuedItem) { items[0].Message = "changed" })
		*core.ParentSessionID = "changed"
	})
	if got := snapshot.SessionActions.Steering[0]; got != "original" {
		t.Fatalf("queue alias: %q", got)
	}
	if snapshot.ParentSessionID == nil || *snapshot.ParentSessionID != "parent" {
		t.Fatalf("parent alias: %+v", snapshot.ParentSessionID)
	}
}

type blockedSummaryEngine struct {
	*ScriptedEngine
	started, release chan struct{}
}

func (e *blockedSummaryEngine) EffectiveThinkingLevel() string {
	close(e.started)
	<-e.release
	return "default"
}

func TestSummaryEngineReadDoesNotBlockSessionLoop(t *testing.T) {
	engine := &blockedSummaryEngine{ScriptedEngine: &ScriptedEngine{}, started: make(chan struct{}), release: make(chan struct{})}
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, engine)
	done := make(chan struct{})
	go func() { _, _ = w.publishedSessionSummary(); close(done) }()
	<-engine.started
	acquired := make(chan struct{})
	go func() { w.mutateCoreForTest(t, func(*SessionCore) {}); close(acquired) }()
	select {
	case <-acquired:
		close(engine.release)
		<-done
	case <-time.After(5 * time.Second):
		close(engine.release)
		<-done
		<-acquired
		t.Fatal("summary engine read blocked session loop")
	}
}

func TestConnectionStateDoesNotWaitForSessionLoop(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	store := NewSessionFile("/work", nil, 0)
	store.AppendEntry("custom", map[string]json.RawMessage{"customType": rawJSON(GoalStateCustomType), "data": rawJSON(types.GoalState{Status: types.GoalStatusActive, Active: true})}, "")
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created, core.CWD, core.Store = true, "/work", store
		core.Enqueue(LaneSteering, QueuedItem{Message: "queued"})
	})
	release := w.holdSessionLoopForTest(t)
	done := make(chan DaemonResponse, 1)
	go func() { done <- w.HandleGetConnectionState() }()
	select {
	case response := <-done:
		if !response.Success {
			t.Fatal(response.Error)
		}
		var state struct {
			CWD            string                `json:"cwd"`
			Goal           types.GoalState       `json:"goal"`
			SessionActions SessionActionSnapshot `json:"sessionActions"`
		}
		raw, err := json.Marshal(response.Data)
		if err != nil {
			release()
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &state); err != nil {
			release()
			t.Fatal(err)
		}
		if state.CWD != "/work" || state.Goal.Status != types.GoalStatusActive || !reflect.DeepEqual(state.SessionActions.Steering, []string{"queued"}) {
			release()
			t.Fatalf("state = %+v", state)
		}
	case <-time.After(5 * time.Second):
		release()
		<-done
		t.Fatal("connection-state reader waited for session loop")
	}
	release()
}

func TestGetStateDoesNotWaitForSessionLoop(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "session"}, nil)
	store := NewSessionFile("/work", nil, 0)
	w.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created, core.CWD, core.Store = true, "/work", store
		parent, epoch := "parent", "epoch"
		core.ParentSessionID, core.CompactionEpoch = &parent, &epoch
		core.Enqueue(LaneSteering, QueuedItem{Message: "queued"})
	})
	release := w.holdSessionLoopForTest(t)
	done := make(chan DaemonResponse, 1)
	go func() { done <- w.HandleGetState() }()
	select {
	case response := <-done:
		release()
		if !response.Success {
			t.Fatal(response.Error)
		}
		var state struct {
			CWD             string                `json:"cwd"`
			IsSessionActive bool                  `json:"isSessionActive"`
			SessionActions  SessionActionSnapshot `json:"sessionActions"`
		}
		raw, err := json.Marshal(response.Data)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &state); err != nil {
			t.Fatal(err)
		}
		if state.CWD != "/work" || !state.IsSessionActive || !reflect.DeepEqual(state.SessionActions.Steering, []string{"queued"}) {
			t.Fatalf("state = %+v", state)
		}
		value := response.Data.(struct {
			SessionSummary
			DaybreakBlue bool `json:"daybreakBlue"`
		})
		*value.ParentSessionID = "changed"
		*value.ContextHealth.CompactionEpoch = "changed"
		value.SessionActions.Steering[0] = "changed"
		again := w.HandleGetState().Data.(struct {
			SessionSummary
			DaybreakBlue bool `json:"daybreakBlue"`
		})
		if *again.ParentSessionID != "parent" || *again.ContextHealth.CompactionEpoch != "epoch" || !reflect.DeepEqual(again.SessionActions.Steering, []string{"queued"}) {
			t.Fatal("state response aliases published facts")
		}
	case <-time.After(5 * time.Second):
		release()
		<-done
		t.Fatal("get_state waited for session loop")
	}
}
