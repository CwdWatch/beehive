package daemon

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestReservationKeyCanonicalizesParentPath(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Join(root, "parent")
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(parent, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	left := NameScope{Depth: 1, Name: "worker", ParentSessionPath: &parent}
	right := NameScope{Depth: 1, Name: "worker", ParentSessionPath: &alias}
	if got, want := ReservationKey(left), ReservationKey(right); got != want {
		t.Fatalf("reservation keys differ for canonical parent aliases: %s != %s", got, want)
	}
}

func TestAgentPeerSummaryProjectsRosterFields(t *testing.T) {
	summary := map[string]any{
		"id": "active", "sessionId": "session", "runtimeKind": "subagent", "cwd": "/work",
		"isStreaming": true, "unfinishedActionCount": float64(2), "sessionName": "child",
		"parentSessionId": "parent", "workerInstanceId": "instance", "sessionFile": "/session.jsonl",
		"rlmDepth": float64(1), "rosterStatus": "running", "rlmChildId": "child-id",
	}
	got := agentPeerSummary(summary)
	want := map[string]any{
		"activeSessionId": "active", "sessionId": "session", "runtimeKind": "subagent", "cwd": "/work",
		"isStreaming": true, "unfinishedActionCount": uint64(2), "sessionName": "child",
		"parentSessionId": "parent", "workerInstanceId": "instance", "sessionPath": "/session.jsonl",
		"rlmDepth": uint64(1), "status": "running", "rlmChildId": "child-id",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("peer summary = %#v, want %#v", got, want)
	}
}

func TestContextHealthProjectUsesInclusiveThresholds(t *testing.T) {
	minToolPercent, minActiveSeconds := 10.0, uint64(4)
	query := contextHealthQuery{minToolPercent: &minToolPercent, minActiveSeconds: &minActiveSeconds, nowMS: 5000}
	summary := map[string]any{
		"activeSessionId": "active", "sessionId": "session", "sessionName": "worker",
		"parentActiveSessionId": "parent", "isStreaming": true,
		"model": map[string]any{"contextWindow": float64(1000)},
		"contextHealth": map[string]any{
			"toolOutputTokens": float64(50), "activeMsSinceCompaction": float64(1000),
			"accruingAsOfMs": float64(1000), "lastReleaseKind": "result",
			"toolResultsSinceRelease": float64(2), "compactionEpoch": "epoch",
		},
	}
	got := query.project(summary)
	want := map[string]any{
		"activeSessionId": "active", "sessionId": "session", "sessionName": "worker",
		"parentActiveSessionId": "parent", "relationship": nil, "isStreaming": true,
		"isCompacting": false, "toolOutputTokens": uint64(50), "contextWindow": uint64(1000),
		"toolOutputPercent": 5.0, "lastReleaseKind": "result", "toolResultsSinceRelease": uint64(2),
		"activeSecondsSinceCompaction": uint64(5), "compactionEpoch": "epoch",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("context health = %#v, want %#v", got, want)
	}
	query.minActiveSeconds = nil
	if got := query.project(summary); got != nil {
		t.Fatalf("tool threshold should reject the row, got %#v", got)
	}
}
