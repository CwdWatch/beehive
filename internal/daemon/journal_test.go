package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/db"
)

func testJournalHome(t *testing.T) string {
	t.Helper()
	home, err := journalHome()
	if err != nil {
		t.Fatal(err)
	}
	return home
}

func TestRecoveryJournalRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	path := filepath.Join(home, "daemon-workers", "worker.recovery.jsonl")
	j, err := OpenWorkerRecoveryJournal(home, path)
	if err != nil {
		t.Fatal(err)
	}
	if err = j.RecordQueueState("a", "s", nil, true, "queued", true); err != nil {
		t.Fatal(err)
	}
	if err = j.RecordTurn("a", "s", nil, &WorkerTurnInFlight{ID: "turn"}, true, "turn"); err != nil {
		t.Fatal(err)
	}
	j, err = OpenWorkerRecoveryJournal(home, path)
	if err != nil {
		t.Fatal(err)
	}
	rows := j.GetLatest()
	if len(rows) != 1 || rows[0].InFlight == nil || rows[0].InFlight.ID != "turn" || rows[0].QueueSuspended == nil || !*rows[0].QueueSuspended {
		t.Fatalf("records: %+v", rows)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("legacy file created: %v", err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	key, err := journalKey(home, path)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err = d.QueryRow("SELECT count(*) FROM journals_recovery WHERE journal=?", key).Scan(&count); err != nil || count != 1 {
		t.Fatalf("configured database rows=%d err=%v", count, err)
	}
}

func TestRecoveryJournalConcurrentWriters(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	path := filepath.Join(home, "daemon-workers", "w.recovery.jsonl")
	a, err := OpenWorkerRecoveryJournal(home, path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := OpenWorkerRecoveryJournal(home, path)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() { defer wg.Done(); errs <- a.RecordQueueState("a", "s", nil, true, "q", true) }()
	go func() {
		defer wg.Done()
		errs <- b.RecordTurn("a", "s", nil, &WorkerTurnInFlight{ID: "turn"}, true, "turn")
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	rows, err := ReadLatestWorkerRecords(home, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].InFlight == nil || rows[0].QueueSuspended == nil || !*rows[0].QueueSuspended {
		t.Fatalf("lost update: %+v", rows)
	}
}

func TestImportJournalsIdempotent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	dir := filepath.Join(home, "daemon-workers", "w")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "worker.recovery.jsonl")
	fixture := `{"activeSessionId":"a","sessionId":"s","busy":true,"operation":"prompt","recordedAt":"now"}` + "\n"
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(dir, "worker.orphans.jsonl")
	if err := os.WriteFile(orphan, []byte(`{"version":1,"ownerPid":7,"pid":42,"active":true,"recordedAt":"now","kernelPid":"invalid","processStartId":42}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	lock := path + ".writer-lock"
	if err := os.WriteFile(lock, nil, 0600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err = importJournals(context.Background(), home, d); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := ReadLatestWorkerRecords(home, path)
	if err != nil || len(rows) != 1 || !rows[0].Busy {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	orphans, err := core.ReadActiveOrphanProcesses(home, orphan, 7)
	if err != nil || len(orphans) != 1 || orphans[0].PID != 42 || orphans[0].KernelPID != nil || orphans[0].ProcessStartID != nil {
		t.Fatalf("orphans=%+v err=%v", orphans, err)
	}
	for _, file := range []string{path, orphan, lock} {
		if _, err = os.Stat(file); !os.IsNotExist(err) {
			t.Fatalf("legacy file remains: %s", file)
		}
		if _, err = os.Stat(filepath.Join(db.LegacyDir(home, "journals"), "w", filepath.Base(file))); err != nil {
			t.Fatal(err)
		}
	}
}

func (j *WorkerRecoveryJournal) RecordQueueSnapshot(activeSessionID string, steering, followUp []WorkerQueueItemRecord, suspended bool) error {
	record := WorkerQueueSnapshotRecord{Version: queueSnapshotVersion, Type: queueSnapshotRecordType, ActiveSessionID: activeSessionID, Steering: steering, FollowUp: followUp, Suspended: suspended, RecordedAt: NowISO()}
	b, err := json.Marshal(record)
	if err != nil {
		return err
	}
	d, key, err := openJournalDB(j.home, j.path)
	if err != nil {
		return err
	}
	_, err = d.Exec("INSERT INTO journals_snapshots VALUES(?,?,?) ON CONFLICT(journal,active_id) DO UPDATE SET payload=excluded.payload", key, activeSessionID, string(b))
	if err == nil {
		j.queueSnapshots[activeSessionID] = record
	}
	return err
}

func TestDeleteWorkerRecoveryJournalForgetsRecords(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "daemon-workers", "worker.recovery.jsonl")
	j, err := OpenWorkerRecoveryJournal(home, path)
	if err != nil {
		t.Fatal(err)
	}
	if err = j.RecordQueueState("a", "s", nil, true, "queued", false); err != nil {
		t.Fatal(err)
	}
	if err = DeleteWorkerRecoveryJournal(home, path); err != nil {
		t.Fatal(err)
	}
	if rows, err := ReadLatestWorkerRecords(home, path); err != nil || len(rows) != 0 {
		t.Fatalf("records after delete = %+v, %v", rows, err)
	}
}
