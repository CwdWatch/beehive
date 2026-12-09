package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCronCorruptStoreDoesNotLoseJobs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.json")
	original := []byte(`{"jobs":[`)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	store := NewAgentCronJobStore(path)
	if _, err := store.ListRlmHeartbeats("live", false); err == nil {
		t.Error("listing a corrupt store must report an error")
	}
	if _, err := store.CreateRlmHeartbeat(CreateAgentCronJobInput{ActiveSessionID: "live", SessionID: "s", SessionFile: "/s", Cwd: "/", Prompt: "check", ScheduleText: "every 10m"}); err == nil {
		t.Error("creating a heartbeat in a corrupt store must fail")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(original) {
		t.Errorf("corrupt store was overwritten: %s", got)
	}
}
