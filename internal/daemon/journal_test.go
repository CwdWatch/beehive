package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestJournalAppendDecodeAndTornTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.recovery.jsonl")
	records := []any{map[string]any{"activeSessionId": "a", "busy": true}, map[string]any{"activeSessionId": "b", "busy": false}}
	if err := appendRecords(path, records); err != nil {
		t.Fatal(err)
	}
	torn, err := tailIsTorn(path)
	if err != nil || torn {
		t.Fatalf("complete journal tail: torn=%v err=%v", torn, err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeJournalLines(b)
	if err != nil || len(got) != 2 {
		t.Fatalf("decode: len=%d err=%v", len(got), err)
	}
	var first map[string]any
	if err = json.Unmarshal(got[0], &first); err != nil || first["activeSessionId"] != "a" {
		t.Fatalf("first record: %v err=%v", first, err)
	}
	if err = os.WriteFile(path, []byte("{\"ok\":true}"), 0600); err != nil {
		t.Fatal(err)
	}
	torn, err = tailIsTorn(path)
	if err != nil || !torn {
		t.Fatalf("unterminated final record should be torn: %v %v", torn, err)
	}
}

func TestQueueSnapshotsSurviveCheckpointCompaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.jsonl")
	journal, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	row := WorkerQueueItemRecord{Message: "go", QueueVisible: true, Policy: "queued", Images: []json.RawMessage{}}
	if err = journal.RecordQueueCheckpoint("a", "session", nil, true, "prompt", []WorkerQueueItemRecord{row}, nil, false); err != nil {
		t.Fatal(err)
	}
	if err = journal.RecordQueueCheckpoint("a", "session", nil, false, "idle", nil, nil, false); err != nil {
		t.Fatal(err)
	}
	latest, err := journal.ReadQueueSnapshots()
	if err != nil {
		t.Fatal(err)
	}
	if got := latest["a"]; len(got.Steering) != 0 || len(got.FollowUp) != 0 {
		t.Fatalf("unexpected last snapshot: %+v", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("worker_queue_snapshot")) || !bytes.Contains(data, []byte(`"type":"queue_snapshot"`)) {
		t.Fatalf("wrong queue record schema: %s", data)
	}
}
