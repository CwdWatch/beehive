package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRosterPublicationFiltersChangesAndTracksRemoval(t *testing.T) {
	p := &RosterPublication{}
	a := json.RawMessage(`{"id":"a","activity":"idle"}`)
	if got, _ := p.Filter(map[string]json.RawMessage{"a": a}, nil); len(got) != 1 {
		t.Fatalf("first publication changed rows=%v", got)
	}
	if got, removed := p.Filter(map[string]json.RawMessage{"a": a}, nil); len(got) != 0 || len(removed) != 0 {
		t.Fatalf("identical update was not suppressed: %v %v", got, removed)
	}
	b := json.RawMessage(`{"id":"a","activity":"working"}`)
	if got, _ := p.Filter(map[string]json.RawMessage{"a": b}, nil); len(got) != 1 {
		t.Fatalf("changed row not published: %v", got)
	}
	if got, removed := p.Filter(nil, []string{"a", "missing"}); len(got) != 0 || len(removed) != 1 || removed[0] != "a" {
		t.Fatalf("removal was not filtered: %v %v", got, removed)
	}
}

func TestRosterPublicationRebaseDoesNotSuppressReplayCall(t *testing.T) {
	p := &RosterPublication{}
	row := map[string]json.RawMessage{"a": json.RawMessage(`{"id":"a"}`)}
	p.RebaseAndPublish(row, nil)
	if got, _ := p.Filter(row, nil); len(got) != 0 {
		t.Fatalf("rebase did not update baseline: %v", got)
	}
}

func TestRosterPublicationIgnoresJSONObjectKeyOrder(t *testing.T) {
	p := &RosterPublication{}
	p.Filter(map[string]json.RawMessage{"a": json.RawMessage(`{"id":"a","state":{"activity":"idle","busy":false}}`)}, nil)
	changed, _ := p.Filter(map[string]json.RawMessage{"a": json.RawMessage(`{"state":{"busy":false,"activity":"idle"},"id":"a"}`)}, nil)
	if len(changed) != 0 {
		t.Fatalf("key-order-only rewrite published: %v", changed)
	}
}

type deltaPushFrame struct {
	Type    string             `json:"type"`
	Changed []AgentRosterEntry `json:"changed"`
	Removed []string           `json:"removed"`
}

func newDeltaTestSupervisor(t testing.TB, activeSessionID, sessionID string) (*Supervisor, *ResidentWorker, string) {
	t.Helper()
	dir := t.TempDir()
	sessionFile := filepath.Join(dir, "session.jsonl")
	if err := os.WriteFile(sessionFile, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	supervisor, err := NewSupervisor(SupervisorOptions{
		SocketPath: filepath.Join(dir, "daemon.sock"),
		AgentDir:   filepath.Join(dir, "agent"),
	})
	if err != nil {
		t.Fatal(err)
	}
	workerID := "w-delta"
	workerInstanceID := "i1"
	descriptor := WorkerDescriptor{
		Version:              2,
		WorkerID:             workerID,
		PID:                  4242,
		SocketPath:           filepath.Join(dir, "worker.sock"),
		RecoveryJournalPath:  filepath.Join(dir, "recovery.jsonl"),
		SupervisorSocketPath: filepath.Join(dir, "daemon.sock"),
		AuthenticationToken:  "delta-token",
		WorkerInstanceID:     &workerInstanceID,
		RootActiveSessionID:  activeSessionID,
		RootSessionID:        &sessionID,
		SessionFile:          sessionFile,
		SessionDir:           dir,
		Lifecycle:            "ready",
	}
	resident := &ResidentWorker{
		WorkerID:       workerID,
		Descriptor:     descriptor,
		DescriptorPath: filepath.Join(dir, "descriptor.json"),
	}
	supervisor.registry.Insert(resident)
	t.Cleanup(func() {
		close(supervisor.events)
		clientEventHubOnce.Delete(supervisor)
		clientEventHubs.Delete(supervisor)
	})
	return supervisor, resident, dir
}

func deltaTestJSON(t testing.TB, value any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func deltaLevelSummary(t testing.TB, dir, id, sessionID, activeSessionID, level string) json.RawMessage {
	return deltaTestJSON(t, map[string]any{
		"id":              id,
		"sessionId":       sessionID,
		"activeSessionId": activeSessionID,
		"activity":        "idle",
		"thinkingLevel":   level,
		"sessionFile":     filepath.Join(dir, "session.jsonl"),
	})
}

func deltaFlipSummary(t testing.TB, dir string, busy bool) json.RawMessage {
	activity := "idle"
	if busy {
		activity = "working"
	}
	return deltaTestJSON(t, map[string]any{
		"id":              "a-delta",
		"lifecycle":       "active",
		"activity":        activity,
		"isSessionActive": busy,
		"isStreaming":     busy,
		"isCompacting":    false,
		"activeSessionId": "a-delta",
		"sessionId":       "s-delta",
		"sessionFile":     filepath.Join(dir, "session.jsonl"),
		"sessionName":     "bench",
		"cwd":             dir,
		"rlmDepth":        0,
		"runtimeKind":     "top-level",
		"messageCount":    12,
		"attachedClients": 0,
		"thinkingLevel":   "default",
		"lastActivityAt":  "2026-09-23T00:00:00.000Z",
		"created":         "2026-09-23T00:00:00.000Z",
		"modified":        "2026-09-23T00:00:00.000Z",
		"workerState":     "ready",
		"workerPid":       4242,
	})
}

func handleDeltaForTest(supervisor *Supervisor, token string, summary json.RawMessage, removed []string, sequence *uint64, instance string) DaemonResponse {
	return supervisor.HandleWorkerRosterDelta(context.Background(), "delta", "worker_roster_delta", WorkerRosterDelta{
		WorkerToken:      token,
		Summary:          summary,
		Removed:          removed,
		Sequence:         sequence,
		WorkerInstanceID: &instance,
	})
}

func deltaRosterLevel(t testing.TB, supervisor *Supervisor, id string) string {
	t.Helper()
	supervisor.rosterMu.Lock()
	defer supervisor.rosterMu.Unlock()
	entry := supervisor.roster.Get(id)
	if entry == nil {
		t.Fatalf("missing roster row %q", id)
		return ""
	}
	var summary map[string]json.RawMessage
	if err := json.Unmarshal(entry.Summary, &summary); err != nil {
		t.Fatal(err)
	}
	var level string
	if err := json.Unmarshal(summary["thinkingLevel"], &level); err != nil {
		t.Fatal(err)
	}
	return level
}

func subscribeDeltaTestClient(t testing.TB, supervisor *Supervisor, id string, roster bool) chan json.RawMessage {
	t.Helper()
	queue := make(chan json.RawMessage, 16)
	hub := supervisor.clientEventHub()
	hub.subscribe(queue, &clientConnection{id: id, roster: roster})
	t.Cleanup(func() { hub.unsubscribe(queue) })
	return queue
}

func takeDeltaPush(t testing.TB, queue <-chan json.RawMessage) deltaPushFrame {
	t.Helper()
	select {
	case raw := <-queue:
		var frame deltaPushFrame
		if err := json.Unmarshal(raw, &frame); err != nil {
			t.Fatal(err)
		}
		if frame.Type != "roster_update" {
			t.Fatalf("outbound frame type %q, want roster_update", frame.Type)
		}
		return frame
	default:
		t.Fatal("no roster update was published")
		return deltaPushFrame{}
	}
}

func assertNoDeltaPush(t testing.TB, queue <-chan json.RawMessage) {
	t.Helper()
	select {
	case raw := <-queue:
		t.Fatalf("unexpected outbound frame: %s", raw)
	default:
	}
}

func TestWorkerRosterDeltaDropsStaleSequences(t *testing.T) {
	supervisor, resident, dir := newDeltaTestSupervisor(t, "s1", "s1")
	instance := "i1"
	zero := uint64(0)
	fresh := supervisor.WriteRosterSummaryForResident(resident, deltaTestJSON(t, map[string]any{
		"id": "s1", "sessionId": "s1", "activeSessionId": "s1", "activity": "idle",
		"thinkingLevel": "off", "sessionFile": filepath.Join(dir, "session.jsonl"),
		"rosterDeltaSequence": zero, "workerInstanceId": instance,
	}))
	if fresh == nil {
		t.Fatal("stamped-zero pull did not start the worker slot")
	}
	if got := deltaRosterLevel(t, supervisor, "s1"); got != "off" {
		t.Fatalf("initial pull level %q, want off", got)
	}
	send := func(level string, sequence *uint64, workerInstance string) DaemonResponse {
		return handleDeltaForTest(supervisor, "delta-token", deltaLevelSummary(t, dir, "s1", "s1", "s1", level), nil, sequence, workerInstance)
	}
	seq2 := uint64(2)
	if response := send("high", &seq2, "i1"); !response.Success {
		t.Fatalf("sequence 2 failed: %#v", response)
	}
	seq1 := uint64(1)
	if response := send("low", &seq1, "i1"); !response.Success {
		t.Fatalf("stale sequence 1 failed: %#v", response)
	}
	if got := deltaRosterLevel(t, supervisor, "s1"); got != "high" {
		t.Fatalf("stale sequence overwrote level: got %q, want high", got)
	}
	seq3 := uint64(3)
	if response := send("low", &seq3, "i1"); !response.Success || deltaRosterLevel(t, supervisor, "s1") != "low" {
		t.Fatalf("sequence 3 did not apply: %#v", response)
	}
	seq4 := uint64(4)
	pulled := deltaTestJSON(t, map[string]any{
		"id": "s1", "sessionId": "s1", "activeSessionId": "s1", "activity": "idle",
		"thinkingLevel": "off", "sessionFile": filepath.Join(dir, "session.jsonl"),
		"rosterDeltaSequence": seq4, "workerInstanceId": instance,
	})
	if entry := supervisor.WriteRosterSummaryForResident(resident, pulled); entry == nil || deltaRosterLevel(t, supervisor, "s1") != "off" {
		t.Fatalf("sequence-4 authoritative pull did not apply: %#v", entry)
	}
	seq4Again := uint64(4)
	if response := send("high", &seq4Again, "i1"); !response.Success || deltaRosterLevel(t, supervisor, "s1") != "off" {
		t.Fatalf("in-flight sequence 4 overwrote pull: %#v", response)
	}
	seq3Pull := uint64(3)
	stalePull := deltaTestJSON(t, map[string]any{
		"id": "s1", "sessionId": "s1", "activeSessionId": "s1", "activity": "idle",
		"thinkingLevel": "medium", "sessionFile": filepath.Join(dir, "session.jsonl"),
		"rosterDeltaSequence": seq3Pull, "workerInstanceId": instance,
	})
	if supervisor.WriteRosterSummaryForResident(resident, stalePull) != nil {
		t.Fatal("older authoritative pull was accepted")
	}
	zeroPull := deltaTestJSON(t, map[string]any{
		"id": "s1", "sessionId": "s1", "activeSessionId": "s1", "activity": "idle",
		"thinkingLevel": "high", "sessionFile": filepath.Join(dir, "session.jsonl"),
		"rosterDeltaSequence": zero, "workerInstanceId": instance,
	})
	if supervisor.WriteRosterSummaryForResident(resident, zeroPull) != nil {
		t.Fatal("delayed zero-counter pull was accepted")
	}
	seq5 := uint64(5)
	if response := send("high", &seq5, "i1"); !response.Success || deltaRosterLevel(t, supervisor, "s1") != "high" {
		t.Fatalf("sequence 5 did not apply: %#v", response)
	}
	equalPull := deltaTestJSON(t, map[string]any{
		"id": "s1", "sessionId": "s1", "activeSessionId": "s1", "activity": "idle",
		"thinkingLevel": "medium", "sessionFile": filepath.Join(dir, "session.jsonl"),
		"rosterDeltaSequence": seq5, "workerInstanceId": instance,
	})
	if supervisor.WriteRosterSummaryForResident(resident, equalPull) == nil || deltaRosterLevel(t, supervisor, "s1") != "medium" {
		t.Fatal("post-push equal-counter pull was not accepted")
	}
	seq5Again := uint64(5)
	if response := send("low", &seq5Again, "i1"); !response.Success || deltaRosterLevel(t, supervisor, "s1") != "medium" {
		t.Fatalf("equal in-flight delta overwrote pull: %#v", response)
	}
	supervisor.rosterMu.Lock()
	supervisor.roster.NoteWorkerGeneration(resident.WorkerID, "i2")
	supervisor.rosterMu.Unlock()
	seq1Replacement := uint64(1)
	if response := send("medium", &seq1Replacement, "i2"); !response.Success || deltaRosterLevel(t, supervisor, "s1") != "medium" {
		t.Fatalf("replacement generation did not restart sequence: %#v", response)
	}
	seqOld := uint64(9_000_000)
	if response := send("high", &seqOld, "i1"); !response.Success || deltaRosterLevel(t, supervisor, "s1") != "medium" {
		t.Fatalf("predecessor delta changed replacement state: %#v", response)
	}
	oldPull := deltaTestJSON(t, map[string]any{
		"id": "s1", "sessionId": "s1", "activeSessionId": "s1", "activity": "idle",
		"thinkingLevel": "low", "sessionFile": filepath.Join(dir, "session.jsonl"),
		"rosterDeltaSequence": seqOld, "workerInstanceId": "i1",
	})
	if supervisor.WriteRosterSummaryForResident(resident, oldPull) != nil {
		t.Fatal("predecessor authoritative pull was accepted")
	}
	oldZeroPull := deltaTestJSON(t, map[string]any{
		"id": "s1", "sessionId": "s1", "activeSessionId": "s1", "activity": "idle",
		"thinkingLevel": "low", "sessionFile": filepath.Join(dir, "session.jsonl"),
		"rosterDeltaSequence": zero, "workerInstanceId": "i1",
	})
	if supervisor.WriteRosterSummaryForResident(resident, oldZeroPull) != nil {
		t.Fatal("predecessor zero-counter pull was accepted")
	}
	if response := send("low", nil, "i2"); !response.Success || deltaRosterLevel(t, supervisor, "s1") != "low" {
		t.Fatalf("unsequenced delta did not apply: %#v", response)
	}
	bad := handleDeltaForTest(supervisor, "wrong-token", deltaLevelSummary(t, dir, "s1", "s1", "s1", "high"), nil, &seqOld, "i2")
	if bad.Success {
		t.Fatalf("wrong token bypassed worker authentication: %#v", bad)
	}
}

func TestWorkerRosterDeltaPushesOneUpdatePerFlip(t *testing.T) {
	supervisor, _, dir := newDeltaTestSupervisor(t, "a-delta", "s-delta")
	rosterQueue := subscribeDeltaTestClient(t, supervisor, "roster", true)
	ordinaryQueue := subscribeDeltaTestClient(t, supervisor, "ordinary", false)
	busy := deltaFlipSummary(t, dir, true)
	if response := handleDeltaForTest(supervisor, "delta-token", busy, nil, nil, "i1"); !response.Success {
		t.Fatalf("busy delta failed: %#v", response)
	}
	frame := takeDeltaPush(t, rosterQueue)
	if len(frame.Changed) != 1 || frame.Changed[0].Status != "running" {
		t.Fatalf("busy flip push = %#v", frame)
	}
	var summary map[string]json.RawMessage
	if err := json.Unmarshal(frame.Changed[0].Summary, &summary); err != nil {
		t.Fatal(err)
	}
	var activeSessionID string
	if err := json.Unmarshal(summary["activeSessionId"], &activeSessionID); err != nil || activeSessionID != "a-delta" {
		t.Fatalf("busy flip active session = %q, err=%v", activeSessionID, err)
	}
	assertNoDeltaPush(t, rosterQueue)
	assertNoDeltaPush(t, ordinaryQueue)
	if response := handleDeltaForTest(supervisor, "delta-token", deltaFlipSummary(t, dir, false), nil, nil, "i1"); !response.Success {
		t.Fatalf("idle delta failed: %#v", response)
	}
	frame = takeDeltaPush(t, rosterQueue)
	if len(frame.Changed) != 1 || frame.Changed[0].Status != "idle" {
		t.Fatalf("idle flip push = %#v", frame)
	}
	assertNoDeltaPush(t, rosterQueue)
	assertNoDeltaPush(t, ordinaryQueue)
}

func TestWorkerRosterDeltaBatchesRemovalsIntoSamePush(t *testing.T) {
	supervisor, _, dir := newDeltaTestSupervisor(t, "a-delta", "s-delta")
	queue := subscribeDeltaTestClient(t, supervisor, "roster", true)
	child := deltaTestJSON(t, map[string]any{
		"activity": "idle", "isSessionActive": false,
		"activeSessionId": "a-child", "sessionId": "s-child", "rlmChildId": "c-1",
		"parentSessionPath": filepath.Join(dir, "session.jsonl"), "runtimeKind": "subagent", "rlmDepth": 1,
	})
	if response := handleDeltaForTest(supervisor, "delta-token", child, nil, nil, "i1"); !response.Success {
		t.Fatalf("child delta failed: %#v", response)
	}
	childPush := takeDeltaPush(t, queue)
	if len(childPush.Changed) != 1 {
		t.Fatalf("child insert push = %#v", childPush)
	}
	childID := childPush.Changed[0].AgentID
	if childID == "" {
		t.Fatal("child insert omitted agent ID")
	}
	if response := handleDeltaForTest(supervisor, "delta-token", deltaFlipSummary(t, dir, true), []string{childID}, nil, "i1"); !response.Success {
		t.Fatalf("parent/removal delta failed: %#v", response)
	}
	frame := takeDeltaPush(t, queue)
	if len(frame.Changed) != 1 || len(frame.Removed) != 1 || frame.Removed[0] != childID {
		t.Fatalf("summary and removal were not batched: %#v", frame)
	}
	assertNoDeltaPush(t, queue)
}

func BenchmarkWorkerRosterDeltaPush(b *testing.B) {
	supervisor, _, dir := newDeltaTestSupervisor(b, "a-delta", "s-delta")
	queue := subscribeDeltaTestClient(b, supervisor, "roster", true)
	for i := 0; i < 50; i++ {
		if response := handleDeltaForTest(supervisor, "delta-token", deltaFlipSummary(b, dir, i%2 == 0), nil, nil, "i1"); !response.Success {
			b.Fatalf("warmup delta failed: %#v", response)
		}
		takeDeltaPush(b, queue)
	}
	b.ReportAllocs()
	b.ResetTimer()
	pushes := 0
	payloadBytes := 0
	var handlerNanos int64
	for i := 0; i < b.N; i++ {
		summary := deltaFlipSummary(b, dir, i%2 == 0)
		start := time.Now()
		response := handleDeltaForTest(supervisor, "delta-token", summary, nil, nil, "i1")
		handlerNanos += time.Since(start).Nanoseconds()
		if !response.Success {
			b.Fatalf("benchmark delta failed: %#v", response)
		}
		frame := takeDeltaPush(b, queue)
		payload, err := json.Marshal(frame)
		if err != nil {
			b.Fatal(err)
		}
		pushes++
		payloadBytes += len(payload)
	}
	b.ReportMetric(float64(pushes)/float64(b.N), "pushes/flip")
	b.ReportMetric(float64(2*pushes)/float64(b.N), "serializations/flip")
	b.ReportMetric(float64(payloadBytes)/float64(b.N), "bytes/flip")
	b.ReportMetric(float64(handlerNanos)/float64(b.N)/1000, "handler-us/flip")
}
