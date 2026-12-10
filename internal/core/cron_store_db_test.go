package core

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func writeCronTestState(store *AgentCronJobStore, session string, state CronJobsState) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	d, err := store.databaseForPaths(store.statePathsLocked())
	if err != nil {
		return err
	}
	if !store.sessionArtifactMode {
		session = store.FilePath
	}
	return d.Tx(context.Background(), func(tx *sql.Tx) error { return writeCronDatabaseState(tx, session, state) })
}

func readCronTestState(store *AgentCronJobStore, session string) (CronJobsState, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	d, err := store.databaseForPaths(store.statePathsLocked())
	if err != nil {
		return CronJobsState{}, err
	}
	if !store.sessionArtifactMode {
		session = store.FilePath
	}
	var state CronJobsState
	err = d.Tx(context.Background(), func(tx *sql.Tx) error { var err error; state, err = readCronDatabaseState(tx, session); return err })
	return state, err
}

func TestCronDatabaseConcurrentStores(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "session-artifacts", "session")
	const writers = 12
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			store := NewSessionArtifactCronJobStore()
			store.RegisterSessionArtifact("session", dir)
			_, err := store.Create(CreateAgentCronJobInput{SessionID: "session", Prompt: "test", ScheduleText: "in 1m"})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	store := NewSessionArtifactCronJobStore()
	store.RegisterSessionArtifact("session", dir)
	got, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != writers {
		t.Fatalf("got %d jobs, want %d", len(got), writers)
	}
}

func TestCronImporterIdempotent(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "session-artifacts", "session", SessionScheduledJobsFilename)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	job := AgentCronJob{ID: "job", Status: JobStatusActive, ActiveSessionID: "live", SessionID: "session", SessionFile: "/session", Cwd: "/", Prompt: "test", Schedule: AgentCronSchedule{Kind: ScheduleKindOnce, Expression: "in 1m"}, CreatedAt: "now", UpdatedAt: "now"}
	if err := WriteJobsState(path, CronJobsState{Jobs: []AgentCronJob{job}}); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := importCronFiles(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	if err := importCronFiles(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(db.LegacyDir(home, "cron"), "session-artifacts", "session", SessionScheduledJobsFilename)); err != nil {
		t.Fatal(err)
	}
	store := NewSessionArtifactCronJobStore()
	store.RegisterSessionArtifact("session", filepath.Dir(path))
	legacy := filepath.Join(db.LegacyDir(home, "cron"), "session-artifacts", "session", SessionScheduledJobsFilename)
	raw, err := os.ReadFile(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	job.Prompt = "newer"
	if err := writeCronTestState(store, "session", CronJobsState{Jobs: []AgentCronJob{job}}); err != nil {
		t.Fatal(err)
	}
	if err := importCronFiles(context.Background(), home, d); err != nil {
		t.Fatal(err)
	}
	got, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []AgentCronJob{job}) {
		t.Fatalf("got %#v", got)
	}
}

func TestCronDatabaseStateRoundTrip(t *testing.T) {
	d, err := db.OpenHome(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	want := CronJobsState{Jobs: []AgentCronJob{{ID: "job"}}, Dispatches: []AgentCronDispatchRecord{{ID: "dispatch", JobID: "job"}}}
	err = d.Tx(context.Background(), func(tx *sql.Tx) error {
		if err := writeCronDatabaseState(tx, "session", want); err != nil {
			return err
		}
		got, err := readCronDatabaseState(tx, "session")
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %#v, want %#v", got, want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
