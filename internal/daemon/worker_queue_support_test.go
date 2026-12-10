package daemon

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
)

func TestQueueCheckpointReplacementPreservesNestedPayloadOnReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.jsonl")
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: path}, nil)
	w.recoveryMu.Lock()
	journal, err := w.recoveryJournalLocked()
	w.recoveryMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	defer w.closeRecoveryJournal()
	w.Core.setQueue(LaneSteering, []QueuedItem{{Message: "old", CustomMessage: json.RawMessage(`{"role":"custom","customType":"notice","details":{"nested":["old"]}}`)}})
	w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "queue_mutated"})
	preview, key := "preview", "key"
	w.Core.setQueue(LaneSteering, []QueuedItem{{Message: "new", Priority: PriorityPinned, Preview: &preview, QueueKey: &key, QueueVisible: true, Policy: TurnDirect, ForcedBatch: true, SkipPromptTemplates: true, Images: []PromptImage{{Data: "a+/=", MIMEType: "image/png"}}, CustomMessage: json.RawMessage(`{"role":"custom","customType":"notice","details":{"nested":[{"large":9007199254740993,"text":"replacement"},null,true],"empty":{}}}`)}})
	w.Core.setQueue(LaneFollowUp, []QueuedItem{{Message: "follow", Priority: PriorityBackground, Policy: TurnInjected, CustomMessage: json.RawMessage(`{"role":"custom","customType":"agent_message","details":{"message":"body","nested":[1,2]}}`)}})
	w.Core.QueuedInputSuspended = true
	want := queueLanes(w.Core)
	w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "queue_mutated"})
	check := func(j *WorkerRecoveryJournal) {
		t.Helper()
		snapshots, err := j.ReadQueueSnapshots()
		if err != nil {
			t.Fatal(err)
		}
		got, ok := snapshots["active"]
		if !ok || !got.Suspended || !reflect.DeepEqual(got.Steering, want.Steering) || !reflect.DeepEqual(got.FollowUp, want.FollowUp) {
			t.Fatalf("checkpoint = %+v, want lanes %+v suspended", got, want)
		}
		steering, follow, suspended, err := restoreQueueSnapshot(j, "active")
		if err != nil || !suspended {
			t.Fatalf("restore suspended=%v err=%v", suspended, err)
		}
		restored := &SessionCore{}
		restored.setQueues(steering, follow)
		if got := queueLanes(restored); !reflect.DeepEqual(got, want) {
			t.Fatalf("restored lanes = %+v, want %+v", got, want)
		}
	}
	check(journal)
	if err := w.closeRecoveryJournal(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	check(reopened)
}
