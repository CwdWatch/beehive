package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestInboxWakeRecoveryKeepsUnreadBody(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	store.Path = filepath.Join(t.TempDir(), "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	mailbox, err := core.OpenMailbox(store.Path + ".mailbox")
	if err != nil {
		t.Fatal(err)
	}
	input := core.Input{ID: "message-id", Kind: "inbox", Message: json.RawMessage(`{}`)}
	if err := mailbox.Accept(&input); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PersistEntry("message", map[string]json.RawMessage{"message": json.RawMessage(`{"role":"custom","customType":"inbox_notice"}`), "inputIds": json.RawMessage(`["message-id"]`)}, NowISO()); err != nil {
		t.Fatal(err)
	}
	mailbox, _, _, err = openInputMailbox(store, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if len(mailbox.Pending()) != 1 {
		t.Fatal("notified but unread inbox payload was discarded")
	}
}

func TestLegacyQueueSnapshotImportsOnce(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	store.Path = filepath.Join(t.TempDir(), "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	legacy := []QueuedItem{{Message: "old queued input"}}
	mailbox, steering, _, err := openInputMailbox(store, legacy, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(steering) != 1 || steering[0].InputID == "" || len(mailbox.Pending()) != 1 {
		t.Fatalf("legacy input was not imported: queue=%+v pending=%+v", steering, mailbox.Pending())
	}
	id := steering[0].InputID
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(store.Path + ".mailbox")
	if err != nil {
		t.Fatal(err)
	}
	end := len(data) - 1
	start := strings.LastIndexByte(string(data[:end]), '\n') + 1
	if err := os.Truncate(store.Path+".mailbox", int64(start)); err != nil {
		t.Fatal(err)
	}
	legacy = []QueuedItem{{Message: "old queued input"}}
	mailbox, steering, _, err = openInputMailbox(store, legacy, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(steering) != 1 || steering[0].InputID != id || len(mailbox.Pending()) != 1 {
		t.Fatalf("partial import was not idempotent: %+v", steering)
	}
	if err := mailbox.Delivered(id); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	legacy = []QueuedItem{{Message: "old queued input"}}
	mailbox, steering, _, err = openInputMailbox(store, legacy, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if len(steering) != 0 || len(mailbox.Pending()) != 0 {
		t.Fatalf("legacy input replayed after delivery: queue=%+v pending=%+v", steering, mailbox.Pending())
	}
}

func TestQueueAdmissionsRefuseFailedCheckpoint(t *testing.T) {
	for _, agent := range []bool{false, true} {
		t.Run(fmt.Sprint(agent), func(t *testing.T) {
			dir := t.TempDir()
			w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: filepath.Join(dir, "recovery")}, nil)
			setCreatedForTest(w)
			journal, err := w.recoveryJournalLocked()
			if err != nil {
				t.Fatal(err)
			}
			defer w.closeRecoveryJournal()
			journal.path = dir
			var response DaemonResponse
			if agent {
				response = w.HandleWorkerDeliverMessage(json.RawMessage(`{"message":"not durable"}`))
			} else {
				response = w.HandleQueue(json.RawMessage(`{"message":"not durable"}`), LaneFollowUp)
			}
			if response.Success {
				t.Fatal("input accepted after queue checkpoint failed")
			}
			if len(w.Core.steeringItems()) != 0 || len(w.Core.followUpItems()) != 0 {
				t.Fatalf("failed admission left queued work: %+v", w.Core)
			}
		})
	}
}

func TestQueueMutationRefusesFailedCheckpoint(t *testing.T) {
	dir := t.TempDir()
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: filepath.Join(dir, "recovery")}, nil)
	setCreatedForTest(w)
	journal, err := w.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	defer w.closeRecoveryJournal()
	journal.path = dir
	done := make(chan TurnSettle, 1)
	w.Core.setQueue(LaneSteering, []QueuedItem{{Message: "preserve", Done: done}})
	response := w.HandleMutateQueuedMessage(map[string]any{"lane": "steering", "index": json.Number("0"), "expectedText": "preserve", "mutation": map[string]any{"type": "delete"}})
	if response["success"] != false {
		t.Fatalf("mutation accepted: %+v", response)
	}
	if len(w.Core.steeringItems()) != 1 || w.Core.steeringItems()[0].Message != "preserve" {
		t.Fatalf("queue changed: %+v", w.Core.steeringItems())
	}
	select {
	case <-done:
		t.Fatal("waiter settled despite failed mutation")
	default:
	}
}

func TestQueueMovePersistsMailboxOrder(t *testing.T) {
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	mailbox, err := core.OpenMailbox(store.Path + ".mailbox")
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	w.mailbox = mailbox
	for _, text := range []string{"first", "second"} {
		item := QueuedItem{InputID: text, Message: text}
		if _, err := w.acceptQueueInputLocked(&item, LaneSteering); err != nil {
			t.Fatal(err)
		}
		w.Core.setQueue(LaneSteering, append(w.Core.steeringItems(), item))
	}
	response := w.HandleMutateQueuedMessage(map[string]any{"lane": "steering", "index": json.Number("0"), "expectedText": "first", "mutation": map[string]any{"type": "move", "direction": json.Number("1")}})
	if response["success"] != true {
		t.Fatalf("mutation failed: %+v", response)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	mailbox, steering, _, err := openInputMailbox(store, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if len(steering) != 2 || steering[0].Message != "second" || steering[1].Message != "first" {
		t.Fatalf("order not restored: %+v", steering)
	}
}

func TestQueueMutationPersistsMailboxReplacement(t *testing.T) {
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	mailbox, err := core.OpenMailbox(store.Path + ".mailbox")
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	w.mailbox = mailbox
	item := QueuedItem{InputID: "one", Message: "old"}
	if _, err := w.acceptQueueInputLocked(&item, LaneSteering); err != nil {
		t.Fatal(err)
	}
	w.Core.setQueue(LaneSteering, []QueuedItem{item})
	response := w.HandleMutateQueuedMessage(map[string]any{"lane": "steering", "index": json.Number("0"), "expectedText": "old", "mutation": map[string]any{"type": "replace", "text": "new", "lane": "followUp"}})
	if response["success"] != true {
		t.Fatalf("mutation failed: %+v", response)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	mailbox, steering, followUp, err := openInputMailbox(store, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if len(steering) != 0 || len(followUp) != 1 || followUp[0].Message != "new" {
		t.Fatalf("replacement not restored: %+v, %+v", steering, followUp)
	}
}

func TestQueueMutationWithdrawsMailboxInput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mailbox")
	mailbox, err := core.OpenMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	w.mailbox = mailbox
	item := QueuedItem{InputID: "one", Message: "remove"}
	if _, err := w.acceptQueueInputLocked(&item, LaneSteering); err != nil {
		t.Fatal(err)
	}
	w.Core.setQueue(LaneSteering, []QueuedItem{item})
	response := w.HandleMutateQueuedMessage(map[string]any{"lane": "steering", "index": json.Number("0"), "expectedText": "remove", "mutation": map[string]any{"type": "delete"}})
	if response["success"] != true {
		t.Fatalf("mutation failed: %+v", response)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	mailbox, err = core.OpenMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if pending := mailbox.Pending(); len(pending) != 0 {
		t.Fatalf("deleted input will replay: %+v", pending)
	}
}

func TestMailboxRecoverySkipsTranscriptInputWithoutDeliveredMarker(t *testing.T) {
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	mailbox, err := core.OpenMailbox(store.Path + ".mailbox")
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{}, nil)
	w.mailbox = mailbox
	item := QueuedItem{InputID: "delivered", Message: "already persisted"}
	if _, err := w.acceptQueueInputLocked(&item, LaneSteering); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PersistEntry("message", map[string]json.RawMessage{"message": json.RawMessage(`{"role":"user","content":"already persisted"}`), "inputId": json.RawMessage(`"delivered"`)}, NowISO()); err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	mailbox, steering, followUp, err := openInputMailbox(store, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if len(steering) != 0 || len(followUp) != 0 || len(mailbox.Pending()) != 0 {
		t.Fatalf("delivered input replayed: %v, %v, %v", steering, followUp, mailbox.Pending())
	}
	if !mailbox.Has("delivered") {
		t.Fatal("recovered id lost")
	}
}

func TestPromptRefusesFailedMailboxAppend(t *testing.T) {
	mailbox, err := core.OpenMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	w.mailbox = mailbox
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	response := w.HandlePrompt(json.RawMessage(`{"message":"not durable"}`), false)
	if response.Success || len(w.Core.steeringItems()) != 0 {
		t.Fatalf("failed append admitted prompt: %+v, %+v", response, w.Core.steeringItems())
	}
}

func TestAbortRefusesFailedMailboxWithdrawal(t *testing.T) {
	mailbox, err := core.OpenMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	w.mailbox = mailbox
	item := QueuedItem{InputID: "one", Message: "keep"}
	if _, err := w.acceptQueueInputLocked(&item, LaneSteering); err != nil {
		t.Fatal(err)
	}
	w.Core.setQueue(LaneSteering, []QueuedItem{item})
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	response := w.HandleAbort()
	if response.Success || len(w.Core.steeringItems()) != 1 || w.Core.AbortRequested {
		t.Fatalf("failed withdrawal changed state: response=%+v queue=%+v", response, w.Core.steeringItems())
	}
}

func TestClearQueueWithdrawsMailboxInput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mailbox")
	mailbox, err := core.OpenMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(w)
	w.mailbox = mailbox
	item := QueuedItem{InputID: "one", Message: "remove"}
	if _, err := w.acceptQueueInputLocked(&item, LaneSteering); err != nil {
		t.Fatal(err)
	}
	w.Core.setQueue(LaneSteering, []QueuedItem{item})
	if response := w.HandleClearQueue(); !response.Success {
		t.Fatalf("clear failed: %+v", response)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
	mailbox, err = core.OpenMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if pending := mailbox.Pending(); len(pending) != 0 {
		t.Fatalf("cleared input will replay: %+v", pending)
	}
}

func TestRestoreActionsRefusesFailedCheckpoint(t *testing.T) {
	dir := t.TempDir()
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: filepath.Join(dir, "recovery")}, nil)
	setCreatedForTest(w)
	journal, err := w.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	defer w.closeRecoveryJournal()
	journal.path = dir
	w.Core.setQueue(LaneSteering, []QueuedItem{{Message: "existing"}})
	response := w.HandleRestoreActions(map[string]any{"snapshot": map[string]any{"formatVersion": 1, "actions": []any{map[string]any{"id": "action", "payload": map[string]any{"text": "restored"}}}}})
	if response["success"] != false {
		t.Fatalf("restore accepted: %+v", response)
	}
	if len(w.Core.steeringItems()) != 1 || w.Core.steeringItems()[0].Message != "existing" || len(w.Core.followUpItems()) != 0 {
		t.Fatalf("queue changed: %+v, %+v", w.Core.steeringItems(), w.Core.followUpItems())
	}
}

func TestPromptRefusesFailedQueueCheckpoint(t *testing.T) {
	dir := t.TempDir()
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: filepath.Join(dir, "recovery")}, nil)
	setCreatedForTest(w)
	journal, err := w.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	defer w.closeRecoveryJournal()
	journal.path = dir
	response := w.HandlePrompt(json.RawMessage(`{"message":"not durable"}`), false)
	if response.Success {
		t.Fatal("prompt accepted after queue checkpoint failed")
	}
	if len(w.Core.steeringItems()) != 0 {
		t.Fatalf("failed admission left queued work: %+v", w.Core.steeringItems())
	}
}

func TestUpdateSnapshotDoesNotOverwriteNewerQueue(t *testing.T) {
	dir := t.TempDir()
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: filepath.Join(dir, "recovery")}, nil)
	setCreatedForTest(w)
	journal, err := w.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	defer w.closeRecoveryJournal()
	w.recoveryMu.Lock()
	done := make(chan DaemonResponse, 1)
	go func() { done <- w.HandleUpdateSnapshot() }()
	// Wait until the snapshot request is blocked on the held recovery lock.
	deadline := time.Now().Add(time.Second)
	for {
		buf := make([]byte, 1<<20)
		stack := string(buf[:runtime.Stack(buf, true)])
		if strings.Contains(stack, "(*Worker).HandleUpdateSnapshot") && strings.Contains(stack, "sync.runtime_SemacquireMutex") {
			break
		}
		if time.Now().After(deadline) {
			w.recoveryMu.Unlock()
			t.Fatal("snapshot did not reach recovery lock")
		}
		runtime.Gosched()
	}
	w.lockCore()
	w.Core.setQueue(LaneSteering, []QueuedItem{{Message: "new input", Priority: PriorityHuman}})
	err = w.recordInboxQueue(journal, "steer_queued", true, w.Core.steeringItems(), w.Core.followUpItems())
	w.unlockCore()
	w.recoveryMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if result := <-done; !result.Success {
		t.Fatalf("snapshot failed: %+v", result)
	}
	steering, _, _, err := restoreQueueSnapshot(journal, "active")
	if err != nil || len(steering) != 1 || steering[0].Message != "new input" {
		t.Fatalf("new input lost: %+v, %v", steering, err)
	}
}

func TestMixedQueueOrderingSurvivesWorkerCheckpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.jsonl")
	journal, err := OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	worker.recoveryJournal = journal
	for _, entry := range []struct {
		lane    Lane
		message string
	}{
		{LaneFollowUp, "follow 1"}, {LaneSteering, "steer 1"},
		{LaneFollowUp, "follow 2"}, {LaneSteering, "steer 2"},
	} {
		worker.Core.Enqueue(entry.lane, QueuedItem{Message: entry.message, Priority: PriorityHuman, Policy: TurnQueued})
		worker.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "queued"})
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	journal, err = OpenWorkerRecoveryJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	steering, followUp, _, err := restoreQueueSnapshot(journal, "active")
	if err != nil {
		t.Fatal(err)
	}
	messages := func(items []QueuedItem) []string {
		result := make([]string, 0, len(items))
		for _, item := range items {
			result = append(result, item.Message)
		}
		return result
	}
	if got, want := messages(steering), []string{"steer 1", "steer 2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("steering = %v, want %v", got, want)
	}
	if got, want := messages(followUp), []string{"follow 1", "follow 2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("follow-up = %v, want %v", got, want)
	}
}

func TestQueueRestoreNullPriorityUsesLegacyDefaults(t *testing.T) {
	for _, tc := range []struct {
		name   string
		custom json.RawMessage
		want   QueuePriority
	}{
		{name: "plain", want: PriorityHuman},
		{name: "custom", custom: json.RawMessage(`{"role":"custom","customType":"notice"}`), want: PriorityBackground},
		{name: "null custom", custom: json.RawMessage(`null`), want: PriorityHuman},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := queueItemFromRecord(WorkerQueueItemRecord{Priority: json.RawMessage(`null`), CustomMessage: tc.custom})
			if item.Priority != tc.want {
				t.Fatalf("priority = %v, want %v", item.Priority, tc.want)
			}
		})
	}
}

func TestQueueSnapshotRoundTripKeepsOrderAndRecoveryFields(t *testing.T) {
	preview, key, admission := "label", "cron:1", "transient"
	core := NewSessionCore("active")
	core.setQueue(LaneSteering, []QueuedItem{{Message: "plain", Priority: PriorityHuman, Preview: &preview, QueueKey: &key, AdmissionID: &admission, QueueVisible: true, Policy: TurnDirect, Images: []PromptImage{{Data: "abc", MIMEType: "image/png"}}}})
	core.setQueue(LaneFollowUp, []QueuedItem{{Message: "injected", Priority: PriorityBackground, CustomMessage: json.RawMessage(`{"role":"custom","customType":"agent_message","details":{"message":"original"}}`), QueueVisible: false, Policy: TurnInjected}})
	snapshot := queueLanes(core)
	if len(snapshot.Steering) != 1 || len(snapshot.FollowUp) != 1 || snapshot.Steering[0].Message != "plain" || snapshot.FollowUp[0].Message != "injected" {
		t.Fatalf("snapshot lost lane order: %#v", snapshot)
	}
	if snapshot.Steering[0].Priority == nil || snapshot.Steering[0].QueueKey == nil {
		t.Fatal("snapshot must preserve priority and queue key")
	}
	journal := &WorkerRecoveryJournal{queueSnapshots: map[string]WorkerQueueSnapshotRecord{
		"active": {Steering: snapshot.Steering, FollowUp: snapshot.FollowUp, Suspended: true},
	}}
	steering, followUp, suspended, err := restoreQueueSnapshot(journal, "active")
	if err != nil || !suspended {
		t.Fatalf("restore suspended=%v err=%v", suspended, err)
	}
	if len(steering) != 1 || steering[0].Policy != TurnDirect || steering[0].AdmissionID != nil || len(steering[0].Images) != 1 {
		t.Fatalf("bad steering restore: %#v", steering)
	}
	if len(followUp) != 1 || followUp[0].Policy != TurnInjected || followUp[0].Priority != PriorityBackground || followUp[0].AgentMessage == nil || *followUp[0].AgentMessage != "original" {
		t.Fatalf("bad follow-up restore: %#v", followUp)
	}
}

// Serde treats a null optional custom_message as None, so it remains batchable.
func TestQueueRestoreNullCustomMessageBatchesAsPlainPrompt(t *testing.T) {
	records := parseSnapshotLane(json.RawMessage(`[{"message":"first","priority":"human","custom_message":null},{"message":"second","priority":"human"}]`))
	journal := &WorkerRecoveryJournal{queueSnapshots: map[string]WorkerQueueSnapshotRecord{
		"active": {Steering: records},
	}}
	steering, _, _, err := restoreQueueSnapshot(journal, "active")
	if err != nil {
		t.Fatal(err)
	}
	core := NewSessionCore("active")
	core.SteeringMode = "all"
	core.setQueue(LaneSteering, steering)
	batch := gatherDeliveryBatch(core, LaneSteering)
	if len(batch) != 2 || batch[0].Message != "first" || batch[1].Message != "second" {
		t.Fatalf("restored plain prompts did not batch: %#v", batch)
	}
}
