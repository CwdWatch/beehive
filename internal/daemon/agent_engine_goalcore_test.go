package daemon

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestBuiltHandlesGoalPublicationIgnoresElapsedAge(t *testing.T) {
	id := "goal-1"
	goal := types.GoalState{Status: types.GoalStatusActive, GoalID: &id, TimeUsedSeconds: 3}
	handles := &BuiltHandles{}
	if handles.publishGoal(&goal) == nil {
		t.Fatal("initial goal should publish")
	}
	goal.TimeUsedSeconds = 4
	if handles.publishGoal(&goal) != nil {
		t.Fatal("elapsed age alone should not republish")
	}
	goal.TokensUsed = 1
	if handles.publishGoal(&goal) == nil {
		t.Fatal("semantic goal change should publish")
	}
}

func TestGoalWakeScheduleUsesMillisecondTimestamp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"session","id":"session-1","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/tmp"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	store := core.NewAgentCronJobStore(filepath.Join(dir, "jobs.json"))
	engine := &AgentSessionEngine{
		config:    AgentEngineConfig{SupervisorLink: &SupervisorLinkConfig{ActiveSessionID: "active-1"}, CronStore: &KernelCronWiring{Store: store}},
		lifecycle: NewEngineLifecycle(dir),
	}
	engine.SetSessionFile(&path)
	at := uint64(time.Now().Add(time.Hour).UnixMilli() / 1000 * 1000)
	if _, ok := engine.armOneShotWakeJob(at, "goal_backoff_wake", "wake", "wake"); !ok {
		t.Fatal("failed to arm wake")
	}
	jobs, err := store.List()
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs = %#v, err = %v", jobs, err)
	}
	if want := "at " + ISOFromUnixMS(at); jobs[0].Schedule.Expression != want {
		t.Fatalf("schedule = %q, want %q", jobs[0].Schedule.Expression, want)
	}
}
