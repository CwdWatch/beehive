package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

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
