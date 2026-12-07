package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestPersistedGoalStateCheckpointReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	rows := []string{
		`{"type":"session","version":3,"id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/tmp"}`,
		`{"type":"custom","id":"g1","timestamp":"2026-01-01T00:00:01.000Z","customType":"thread_goal_state","data":{"active":true,"status":"active","goalId":"id","objective":"objective","tokenBudget":9007199254740999,"tokensUsed":9007199254740993,"timeUsedSeconds":17,"continuationsUsed":4,"createdAt":10,"updatedAt":20,"noProgressStreak":3,"noProgressTurnMs":-5,"lastReason":"reason","lastError":"error"}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	str := func(s string) *string { return &s }
	u64 := func(n uint64) *uint64 { return &n }
	u32 := func(n uint32) *uint32 { return &n }
	i64 := func(n int64) *int64 { return &n }
	want := &types.GoalState{Active: true, Status: types.GoalStatusActive, GoalID: str("id"), Objective: str("objective"), TokenBudget: u64(9007199254740999), TokensUsed: 9007199254740993, TimeUsedSeconds: 17, ContinuationsUsed: 4, CreatedAt: u64(10), UpdatedAt: u64(20), NoProgressStreak: u32(3), NoProgressTurnMs: i64(-5), LastReason: str("reason"), LastError: str("error")}
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := GoalStateInSessionStore(store); !reflect.DeepEqual(got, want) {
		t.Fatalf("branch state = %#v, want %#v", got, want)
	}
	for i := 0; i < 2; i++ {
		got, err := PersistedGoalState(path)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("reopen %d: state = %#v, want %#v", i, got, want)
		}
	}
}

func TestPersistedGoalStatePrefersWindowSnapshot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	rows := []string{
		`{"type":"session","version":3,"id":"goal-session","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/tmp"}`,
		`{"type":"message","id":"m1","timestamp":"2026-01-01T00:00:01.000Z","message":{"role":"user","content":"hi","timestamp":0}}`,
		`{"type":"custom","id":"g1","parentId":"m1","timestamp":"2026-01-01T00:00:02.000Z","customType":"thread_goal_state","data":{"active":true,"status":"active","goalId":"file-goal","objective":"from file","tokensUsed":1,"timeUsedSeconds":1,"continuationsUsed":0}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := core.OpenWindow(path); err != nil {
		t.Fatal(err)
	}

	cachePath := strings.TrimSuffix(path, filepath.Ext(path)) + ".window-cache.json"
	cache, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal(cache, &snapshot); err != nil {
		t.Fatal(err)
	}
	snapshot["goal"] = json.RawMessage(`{"active":true,"status":"active","goalId":"snapshot-goal","objective":"from snapshot","tokensUsed":2,"timeUsedSeconds":2,"continuationsUsed":1}`)
	cache, err = json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, cache, 0o600); err != nil {
		t.Fatal(err)
	}

	alias := filepath.Dir(path) + string(os.PathSeparator) + "." + string(os.PathSeparator) + filepath.Base(path)
	state, err := PersistedGoalState(alias)
	if err != nil {
		t.Fatal(err)
	}
	if state == nil || state.GoalID == nil || *state.GoalID != "snapshot-goal" {
		t.Fatalf("state = %#v, want snapshot goal", state)
	}
}
