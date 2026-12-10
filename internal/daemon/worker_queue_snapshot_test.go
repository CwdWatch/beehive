package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

// QueueLanes is the durable projection of pending work; completion channels and
// transient admission IDs are intentionally excluded from recovery records.
type QueueLanes struct {
	Steering []WorkerQueueItemRecord
	FollowUp []WorkerQueueItemRecord
}

// QueueLanes snapshots both lanes without changing their admission order.
func queueLanes(core *SessionCore) QueueLanes {
	return QueueLanes{Steering: queueLaneRecords(core.steeringItems()), FollowUp: queueLaneRecords(core.followUpItems())}
}

func TestInboxWakeRecoveryKeepsUnreadBody(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	store := NewSessionFile(t.TempDir(), nil, 0)
	store.Path = filepath.Join(t.TempDir(), "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	mailbox, _, _, err := openTestInputMailbox(store, nil)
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
	mailbox, _, _, err = openTestInputMailbox(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if len(mailbox.Pending()) != 1 {
		t.Fatal("notified but unread inbox payload was discarded")
	}
}

func TestOpenInputMailboxWithoutPendingInputsSkipsTranscript(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	store := NewSessionFile(t.TempDir(), nil, 0)
	store.Path = filepath.Join(t.TempDir(), "unwritten.jsonl")
	mailbox, _, _, err := openTestInputMailbox(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := mailbox.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyQueueSnapshotImportsOnce(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	store := NewSessionFile(t.TempDir(), nil, 0)
	store.Path = filepath.Join(t.TempDir(), "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	legacy := []QueuedItem{{Message: "old queued input"}}
	mailbox, steering, _, err := openTestInputMailbox(store, func() ([]QueuedItem, []QueuedItem, error) { return legacy, nil, nil })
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
	legacy = []QueuedItem{{Message: "old queued input"}}
	mailbox, steering, _, err = openTestInputMailbox(store, func() ([]QueuedItem, []QueuedItem, error) { return legacy, nil, nil })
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
	mailbox, steering, _, err = openTestInputMailbox(store, func() ([]QueuedItem, []QueuedItem, error) { return legacy, nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if len(steering) != 0 || len(mailbox.Pending()) != 0 {
		t.Fatalf("legacy input replayed after delivery: queue=%+v pending=%+v", steering, mailbox.Pending())
	}
}

func TestQueueAdmissionsRefuseFailedCheckpoint(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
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
			badHome := filepath.Join(dir, "not-a-directory")
			if err := os.WriteFile(badHome, nil, 0600); err != nil {
				t.Fatal(err)
			}
			journal.home = badHome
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
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: filepath.Join(dir, "recovery")}, nil)
	setCreatedForTest(w)
	journal, err := w.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	defer w.closeRecoveryJournal()
	badHome := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(badHome, nil, 0600); err != nil {
		t.Fatal(err)
	}
	journal.home = badHome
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
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	mailbox, _, _, err := openTestInputMailbox(store, nil)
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
	mailbox, steering, _, err := openTestInputMailbox(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if len(steering) != 2 || steering[0].Message != "second" || steering[1].Message != "first" {
		t.Fatalf("order not restored: %+v", steering)
	}
}

func TestQueueMutationPersistsMailboxReplacement(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	mailbox, _, _, err := openTestInputMailbox(store, nil)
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
	mailbox, steering, followUp, err := openTestInputMailbox(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if len(steering) != 0 || len(followUp) != 1 || followUp[0].Message != "new" {
		t.Fatalf("replacement not restored: %+v, %+v", steering, followUp)
	}
}

func TestQueueMutationWithdrawsMailboxInput(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "mailbox")
	mailbox, err := openTestMailbox(path)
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
	mailbox, err = openTestMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if pending := mailbox.Pending(); len(pending) != 0 {
		t.Fatalf("deleted input will replay: %+v", pending)
	}
}

func TestMailboxRecoverySkipsTranscriptInputWithoutDeliveredMarker(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	store := NewSessionFile(dir, nil, 0)
	store.Path = filepath.Join(dir, "session.jsonl")
	if err := store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	mailbox, _, _, err := openTestInputMailbox(store, nil)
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
	mailbox, steering, followUp, err := openTestInputMailbox(store, nil)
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
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	mailbox, err := openTestMailbox(filepath.Join(t.TempDir(), "mailbox"))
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

func TestAbortRefusesFailedSuspensionCheckpoint(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: filepath.Join(dir, "journal")}, nil)
	setCreatedForTest(worker)
	journal, err := worker.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	defer worker.closeRecoveryJournal()
	badHome := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(badHome, nil, 0600); err != nil {
		t.Fatal(err)
	}
	journal.home = badHome
	if reply := worker.HandleAbort(); reply.Success {
		t.Fatal("abort succeeded without recording suspension")
	}
	if worker.Core.QueuedInputSuspended {
		t.Fatal("failed abort suspended in-memory input")
	}
}

func TestAbortRefusesFailedMailboxWithdrawal(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	mailbox, err := openTestMailbox(filepath.Join(t.TempDir(), "mailbox"))
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: filepath.Join(t.TempDir(), "journal")}, nil)
	setCreatedForTest(w)
	journal, err := w.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	defer w.closeRecoveryJournal()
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
	if state := journal.latest["active"].QueueSuspended; state == nil || *state {
		t.Fatal("failed withdrawal left suspension recorded")
	}
}

func TestClearQueueWithdrawsMailboxInput(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "mailbox")
	mailbox, err := openTestMailbox(path)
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
	mailbox, err = openTestMailbox(path)
	if err != nil {
		t.Fatal(err)
	}
	defer mailbox.Close()
	if pending := mailbox.Pending(); len(pending) != 0 {
		t.Fatalf("cleared input will replay: %+v", pending)
	}
}

func TestRestoreActionsRefusesFailedCheckpoint(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: filepath.Join(dir, "recovery")}, nil)
	setCreatedForTest(w)
	journal, err := w.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	defer w.closeRecoveryJournal()
	badHome := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(badHome, nil, 0600); err != nil {
		t.Fatal(err)
	}
	journal.home = badHome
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
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	dir := t.TempDir()
	w := NewWorker(WorkerConfig{ActiveSessionID: "active", RecoveryJournalPath: filepath.Join(dir, "recovery")}, nil)
	setCreatedForTest(w)
	journal, err := w.recoveryJournalLocked()
	if err != nil {
		t.Fatal(err)
	}
	defer w.closeRecoveryJournal()
	badHome := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(badHome, nil, 0600); err != nil {
		t.Fatal(err)
	}
	journal.home = badHome
	response := w.HandlePrompt(json.RawMessage(`{"message":"not durable"}`), false)
	if response.Success {
		t.Fatal("prompt accepted after queue checkpoint failed")
	}
	if len(w.Core.steeringItems()) != 0 {
		t.Fatalf("failed admission left queued work: %+v", w.Core.steeringItems())
	}
}

func TestQueueRestoreNullPriorityUsesLegacyDefaults(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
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
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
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
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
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
