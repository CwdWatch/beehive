package daemon

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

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
