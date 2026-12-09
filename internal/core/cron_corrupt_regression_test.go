package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCronInvalidSchemaDoesNotLoseJobs(t *testing.T) {
	for name, original := range map[string]string{
		"missing jobs":     `{"dispatches":[]}`,
		"null jobs":        `{"jobs":null,"dispatches":[]}`,
		"invalid row":      `{"jobs":[{"id":"bad"}],"dispatches":[]}`,
		"invalid dispatch": `{"jobs":[],"dispatches":[false]}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "jobs.json")
			if err := os.WriteFile(path, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			store := NewAgentCronJobStore(path)
			if _, err := store.List(); err == nil {
				t.Error("listing invalid schema must fail")
			}
			if _, err := store.Due(NowMillis()); err == nil {
				t.Error("due lookup of invalid schema must fail")
			}
			if _, err := store.ManageHeartbeat("live", "job", HeartbeatManagementPause, NowMillis()); err == nil {
				t.Error("management of invalid schema must fail")
			}
			if _, err := store.CreateRlmHeartbeat(CreateAgentCronJobInput{ActiveSessionID: "live", SessionID: "s", SessionFile: "/s", Cwd: "/", Prompt: "check", ScheduleText: "every 10m"}); err == nil {
				t.Error("mutation of invalid schema must fail")
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != original {
				t.Errorf("invalid store was overwritten: %s", got)
			}
		})
	}
}

func TestCronMutationRejectsCorruptPartitionBeforeWritingOthers(t *testing.T) {
	root := t.TempDir()
	store := NewSessionArtifactCronJobStore()
	store.RegisterSessionArtifact("first", filepath.Join(root, "a"))
	store.RegisterSessionArtifact("second", filepath.Join(root, "b"))
	first := filepath.Join(root, "a", SessionScheduledJobsFilename)
	second := filepath.Join(root, "b", SessionScheduledJobsFilename)
	if err := os.MkdirAll(filepath.Dir(second), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte(`{"jobs":[false],"dispatches":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := store.CreateRlmHeartbeat(CreateAgentCronJobInput{ActiveSessionID: "live", SessionID: "first", SessionFile: "/s", Cwd: "/", Prompt: "check", ScheduleText: "every 10m"})
	if err == nil {
		t.Fatal("corrupt partition should reject mutation")
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatalf("other partition was modified despite rejection: %v", err)
	}
}

func TestCronLegacyStoreWithoutDispatchesRemainsReadable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.json")
	if err := os.WriteFile(path, []byte(`{"jobs":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	store := NewAgentCronJobStore(path)
	if _, err := store.CreateRlmHeartbeat(CreateAgentCronJobInput{ActiveSessionID: "live", SessionID: "s", SessionFile: "/s", Cwd: "/", Prompt: "check", ScheduleText: "every 10m"}); err != nil {
		t.Fatalf("legacy state should be writable: %v", err)
	}
}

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
