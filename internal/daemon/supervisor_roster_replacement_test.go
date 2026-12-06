package daemon

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestRosterReplacementDeltaRemovesOldRoot(t *testing.T) {
	supervisor, _, dir := newDeltaTestSupervisor(t, "active", "old")
	queue := subscribeDeltaTestClient(t, supervisor, "client", true)
	summary := func(id, file string) json.RawMessage {
		return deltaTestJSON(t, map[string]any{"sessionId": id, "activeSessionId": "active", "sessionFile": filepath.Join(dir, file)})
	}
	one, two := uint64(1), uint64(2)
	handleDeltaForTest(supervisor, "delta-token", summary("old", "old.jsonl"), nil, &one, "i1")
	takeDeltaPush(t, queue)
	handleDeltaForTest(supervisor, "delta-token", summary("new", "new.jsonl"), nil, &two, "i1")
	frame := takeDeltaPush(t, queue)
	if len(frame.Changed) != 1 || frame.Changed[0].AgentID != "new" || len(frame.Removed) != 1 || frame.Removed[0] != "old" {
		t.Fatalf("replacement frame = %#v", frame)
	}
	supervisor.rosterMu.Lock()
	defer supervisor.rosterMu.Unlock()
	if supervisor.roster.Get("old") != nil || supervisor.roster.Get("new") == nil {
		t.Fatalf("replacement left stale roster: %#v", supervisor.roster.Entries())
	}
}

func TestRosterRemovalOnlyEncodesEmptyChangedArray(t *testing.T) {
	supervisor, _, dir := newDeltaTestSupervisor(t, "active", "old")
	queue := subscribeDeltaTestClient(t, supervisor, "client", true)
	supervisor.WriteRosterSummary(deltaTestJSON(t, map[string]any{"sessionId": "old", "sessionFile": filepath.Join(dir, "old.jsonl")}), nil)
	takeDeltaPush(t, queue)
	supervisor.PushRosterUpdate(nil, []string{"old"})
	raw := <-queue
	var frame map[string]json.RawMessage
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatal(err)
	}
	if string(frame["changed"]) != "[]" {
		t.Fatalf("changed = %s, want []", frame["changed"])
	}
}
