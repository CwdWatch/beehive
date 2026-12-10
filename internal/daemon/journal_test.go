package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestQueueCheckpointPersistsSuspensionWithoutSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery")
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: path}, nil)
	worker.recoveryMu.Lock()
	journal, err := worker.recoveryJournalLocked()
	worker.recoveryMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	defer worker.closeRecoveryJournal()
	worker.Core.QueuedInputSuspended = true
	worker.Core.setQueue(LaneFollowUp, []QueuedItem{{Message: "pending"}})
	if err := worker.checkpointQueueRecovery(QueueCheckpoint{Operation: "queue_suspended"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(`"type":"queue_snapshot"`)) {
		t.Fatalf("new queue snapshot was written: %s", data)
	}
	if got := journal.latest["active"].QueueSuspended; got == nil || !*got {
		t.Fatal("suspension was not saved")
	}
}

func TestRecoveryUsesLifecycleSuspensionWithoutSnapshot(t *testing.T) {
	journal, err := OpenWorkerRecoveryJournal(filepath.Join(t.TempDir(), "recovery"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	if got := recoverQueueSuspension(journal, "active", "session", true); !got {
		t.Fatal("legacy suspension fallback lost")
	}
	if err := journal.RecordQueueState("active", "session", nil, false, "pause", true); err != nil {
		t.Fatal(err)
	}
	if got := recoverQueueSuspension(journal, "active", "session", false); !got {
		t.Fatal("durable suspension not restored")
	}
	if err := journal.RecordQueueState("active", "session", nil, false, "resume", false); err != nil {
		t.Fatal(err)
	}
	if got := recoverQueueSuspension(journal, "active", "session", true); got {
		t.Fatal("stale legacy suspension overrode resume")
	}
}

func TestRecoveryJournalPreservesSuspensionAcrossTurnBoundaries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery")
	journal, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.RecordQueueState("active", "session", nil, true, "pause", true); err != nil {
		t.Fatal(err)
	}
	if err := journal.RecordTurn("active", "session", nil, &WorkerTurnInFlight{ID: "turn", InputIDs: []string{"input"}}, true, "turn_started"); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	journal, err = OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	records := journal.GetLatest()
	if len(records) != 1 || records[0].QueueSuspended == nil || !*records[0].QueueSuspended {
		t.Fatalf("suspension lost: %+v", records)
	}
	if err := journal.RecordQueueState("active", "session", nil, false, "resume", false); err != nil {
		t.Fatal(err)
	}
	if got := journal.GetLatest(); got[0].QueueSuspended == nil || *got[0].QueueSuspended {
		t.Fatalf("resume not saved: %+v", got)
	}
}

func TestRecoveryJournalKeepsInFlightTurnAcrossOtherRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery")
	journal, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	turn := &WorkerTurnInFlight{ID: "turn", InputIDs: []string{"input"}}
	if err := journal.RecordTurn("active", "session", nil, turn, true, "turn_started"); err != nil {
		t.Fatal(err)
	}
	if err := journal.Record("active", "session", nil, true, "steer_queued"); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	journal, err = OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	records := journal.GetLatest()
	if len(records) != 1 || records[0].InFlight == nil || records[0].InFlight.ID != "turn" || len(records[0].InFlight.InputIDs) != 1 || records[0].InFlight.InputIDs[0] != "input" {
		t.Fatalf("lost in-flight turn: %+v", records)
	}
	if err := journal.RecordTurn("active", "session", nil, nil, false, "turn_end"); err != nil {
		t.Fatal(err)
	}
	if got := journal.GetLatest(); len(got) != 1 || got[0].InFlight != nil {
		t.Fatalf("turn not cleared: %+v", got)
	}
}

// Rust serializes WorkerRecoveryRecord through serde_json::to_value, which leaves HTML characters unescaped.
func TestRecoveryJournalRustRecordReopenAndReencode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.recovery.jsonl")
	fixture := `{"activeSessionId":"a","sessionId":"s","sessionFile":"/tmp/<session>&file","busy":true,"operation":"prompt <&>","recordedAt":"2026-01-02T03:04:05Z"}` + "\n"
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	journal, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	appendPath := filepath.Join(t.TempDir(), "append.jsonl")
	if err := appendRecord(appendPath, journal.GetLatest()[0]); err != nil {
		t.Fatal(err)
	}
	appended, err := os.ReadFile(appendPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(appended) != fixture {
		t.Fatalf("appended journal = %s, want %s", appended, fixture)
	}
	if err := journal.compact(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != fixture {
		t.Fatalf("re-encoded journal = %s, want %s", got, fixture)
	}
}

func TestRecoveryJournalRustUnicodeLineSeparators(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.jsonl")
	journal, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	operation := "prompt     literal \\u2028"
	for _, busy := range []bool{true, false} {
		if err := journal.Record("a", "s", nil, busy, operation); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(bytes.TrimSpace(data), &fields); err != nil {
			t.Fatal(err)
		}
		expected := `"prompt     literal \\u2028"`
		if string(fields["operation"]) != expected {
			t.Fatalf("busy=%v operation bytes = %s, want %s", busy, fields["operation"], expected)
		}
	}
}

func TestRecoveryJournalPersistsChangedSessionID(t *testing.T) {
	for _, checkpoint := range []bool{false, true} {
		t.Run(map[bool]string{false: "record", true: "checkpoint"}[checkpoint], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "worker.jsonl")
			journal, err := OpenWorkerRecoveryJournal(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"old", "new"} {
				if checkpoint {
					err = journal.RecordQueueState("active", id, nil, true, "prompt", false)
				} else {
					err = journal.Record("active", id, nil, true, "prompt")
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := journal.Close(); err != nil {
				t.Fatal(err)
			}
			records, err := ReadLatestWorkerRecords(path)
			if err != nil {
				t.Fatal(err)
			}
			if len(records) != 1 || records[0].SessionID != "new" {
				t.Fatalf("records: %+v", records)
			}
		})
	}
}

func TestQueueSnapshotRestoresTemplateExtensionAndIgnoresUnknownValue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.jsonl")
	fixture := `{"type":"queue_snapshot","version":2,"active_session_id":"a","steering":[{"message":"preserved","skip_prompt_templates":true},{"message":"unknown","skip_prompt_templates":"future"}],"follow_up":[]}` + "\n"
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	journal, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	snapshots, err := journal.ReadQueueSnapshots()
	if err != nil {
		t.Fatal(err)
	}
	lane := snapshots["a"].Steering
	if len(lane) != 2 || lane[0].Message != "preserved" || !lane[0].SkipPromptTemplates || lane[1].Message != "unknown" || lane[1].SkipPromptTemplates {
		t.Fatalf("restored lane = %#v", lane)
	}
}

func TestQueueSnapshotLaneSkipsNullEntries(t *testing.T) {
	lane := parseSnapshotLane(json.RawMessage(`[null,"", "hello", null]`))
	if len(lane) != 2 || lane[0].Message != "" || lane[1].Message != "hello" {
		t.Fatalf("restored lane = %#v, want only the two string entries", lane)
	}
}

func TestQueueSnapshotLaneValidatesAndProjectsImages(t *testing.T) {
	lane := parseSnapshotLane(json.RawMessage(`[
		{"message":"valid","images":[{"data":"abc","mimeType":"image/png","extra":true}]},
		{"message":"missing","images":[{"data":"abc"}]},
		{"message":"null","images":[{"data":null,"mimeType":"image/png"}]},
		{"message":"scalar","images":["bad"]}
	]`))
	if len(lane) != 1 || lane[0].Message != "valid" || len(lane[0].Images) != 1 || string(lane[0].Images[0]) != `{"data":"abc","mimeType":"image/png"}` {
		t.Fatalf("restored lane = %#v", lane)
	}
}

func TestQueueSnapshotCompactionNormalizesCustomMessage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.jsonl")
	fixture := `{"type":"queue_snapshot","version":2,"active_session_id":"a","steering":[{"message":"one","custom_message":{"z":1e0,"a":{"x":1,"x":2}}},{"message":"two","custom_message":null}],"follow_up":[]}`
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	journal, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"custom_message":{"z":1.0,"a":{"x":2}}`)) || bytes.Contains(data, []byte(`"custom_message":null`)) {
		t.Fatalf("unexpected compacted custom messages: %s", data)
	}
}

func TestQueueSnapshotCompactionNormalizesMissingLanes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.jsonl")
	fixture := `{"type":"queue_snapshot","version":2,"active_session_id":"a","follow_up":null}`
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	journal, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal(data, &snapshot); err != nil {
		t.Fatal(err)
	}
	for _, lane := range []string{"steering", "follow_up"} {
		if string(snapshot[lane]) != "[]" {
			t.Fatalf("%s = %s, want []", lane, snapshot[lane])
		}
	}
}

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

func TestRecoveryJournalSerdeAndTornTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.jsonl")
	fixture := `{"activeSessionId":"a","sessionId":"s","busy":true,"operation":"prompt","recordedAt":"now"}
{"activeSessionId":"a","busy":false,"recordedAt":"later"}
{"type":"queue_snapshot","version":2,"active_session_id":"a","steering":[{"message":"visible"},{"message":"hidden","queue_visible":false},{"queue_visible":true}],"follow_up":[],"recorded_at":"now"}
{"activeSessionId":"a"`
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	journal, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	records := journal.GetLatest()
	if len(records) != 1 || !records[0].Busy || records[0].SessionID != "s" {
		t.Fatalf("records: %+v", records)
	}
	snapshots, err := journal.ReadQueueSnapshots()
	if err != nil {
		t.Fatal(err)
	}
	rows := snapshots["a"].Steering
	if len(rows) != 2 || !rows[0].QueueVisible || rows[1].QueueVisible || rows[0].Policy != "queued" {
		t.Fatalf("rows: %+v", rows)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 || data[len(data)-1] != '\n' {
		t.Fatalf("tail not healed: %q", data)
	}
}

func TestWorkerRecoveryRecordIgnoresDifferentlyCasedFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.jsonl")
	fixture := `{"activeSessionId":"a","sessionId":"s","busy":true,"Busy":false,"operation":"prompt","recordedAt":"now"}` + "\n"
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	records, err := ReadLatestWorkerRecords(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || !records[0].Busy {
		t.Fatalf("records = %+v, want Rust-compatible busy verdict", records)
	}
}

// RecordQueueSnapshot writes a legacy fixture for migration tests.
func (j *WorkerRecoveryJournal) RecordQueueSnapshot(activeSessionID string, steering, followUp []WorkerQueueItemRecord, suspended bool) error {
	record := WorkerQueueSnapshotRecord{Version: queueSnapshotVersion, Type: queueSnapshotRecordType, ActiveSessionID: activeSessionID, Steering: steering, FollowUp: followUp, Suspended: suspended, RecordedAt: NowISO()}
	if record.Steering == nil {
		record.Steering = []WorkerQueueItemRecord{}
	}
	if record.FollowUp == nil {
		record.FollowUp = []WorkerQueueItemRecord{}
	}
	if err := appendRecord(j.path, record); err != nil {
		return err
	}
	j.queueSnapshots[activeSessionID] = record
	return nil
}
