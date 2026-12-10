package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/db"
	"github.com/csmoke66/beehive/internal/types"
	"github.com/google/uuid"
)

var errSessionReplacing = errors.New("session replacement in progress")

type sessionReplacementState struct {
	generation uint64
	done       chan struct{}
}

// lockAdmissionRecovery waits without worker locks and returns with recoveryMu
// held. A second overlapping replacement is reported instead of retried again.
func (w *Worker) lockAdmissionRecovery(ctx context.Context) (bool, error) {
	waited := false
	for attempt := 0; attempt < 2; attempt++ {
		w.recoveryMu.Lock()
		state := w.replacement.Load()
		if state == nil {
			return waited, nil
		}
		w.recoveryMu.Unlock()
		if attempt != 0 {
			return waited, fmt.Errorf("%w: generation %d", errSessionReplacing, state.generation)
		}
		waited = true
		select {
		case <-state.done:
		case <-ctx.Done():
			return waited, ctx.Err()
		}
	}
	return waited, errSessionReplacing
}

var errEngineSessionReplaced = errors.New("engine admission belongs to a replaced session")

func (w *Worker) checkEngineAdmissionGeneration(generation uint64) error {
	if w.replacement.Load() != nil || w.replacementGeneration.Load() != generation {
		return errEngineSessionReplaced
	}
	return nil
}

// lockEngineAdmission returns with recoveryMu held only for the current session generation.
func (w *Worker) lockEngineAdmission(generation uint64) error {
	if err := w.checkEngineAdmissionGeneration(generation); err != nil {
		return err
	}
	w.recoveryMu.Lock()
	if err := w.checkEngineAdmissionGeneration(generation); err != nil {
		w.recoveryMu.Unlock()
		return err
	}
	return nil
}

// openInputMailbox recovers the mailbox before publishing the created session.
func parkedRowsFromMailbox(mailbox *core.Mailbox) []parkedTurnRow {
	if mailbox == nil {
		return nil
	}
	var rows []parkedTurnRow
	for _, input := range mailbox.Pending() {
		if input.Kind == "parked" {
			rows = append(rows, parkedTurnRow{InputID: input.ID, Row: append(json.RawMessage(nil), input.Message...)})
		}
	}
	return rows
}

func openInputMailbox(store *SessionFile, loadLegacy func() ([]QueuedItem, []QueuedItem, error), home string) (*core.Mailbox, []QueuedItem, []QueuedItem, error) {
	if store.Path == "" {
		return nil, nil, nil, nil
	}
	if home == "" {
		return nil, nil, nil, errors.New("mailbox requires agent directory")
	}
	d, err := db.OpenHome(home)
	if err != nil {
		return nil, nil, nil, err
	}
	mailbox, err := core.OpenMailboxDB(d, store.Header.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	fail := func(err error) (*core.Mailbox, []QueuedItem, []QueuedItem, error) {
		mailbox.Close()
		return nil, nil, nil, err
	}
	var consumed, read []string
	var settled []SessionStoreEntry
	// Only pending inputs can be settled, so the transcript scan is skipped when none are.
	if len(mailbox.Pending()) > 0 {
		full, err := OpenSessionFile(store.Path)
		if err != nil {
			return fail(err)
		}
		settled = full.Entries
	}
	for _, row := range settled {
		var id string
		if json.Unmarshal(row.Fields["inputId"], &id) == nil && id != "" && mailbox.Has(id) {
			consumed = append(consumed, id)
		}
		var ids []string
		if json.Unmarshal(row.Fields["inputIds"], &ids) == nil {
			var message struct {
				Role string `json:"role"`
			}
			_ = json.Unmarshal(row.Fields["message"], &message)
			for _, id := range ids {
				if !mailbox.Has(id) {
					continue
				}
				if message.Role == "toolResult" {
					read = append(read, id)
				} else {
					consumed = append(consumed, id)
				}
			}
		}
	}
	if err := mailbox.ConsumeMany(consumed); err != nil {
		return fail(err)
	}
	if err := mailbox.DeliverMany(read); err != nil {
		return fail(err)
	}
	var steering, followUp []QueuedItem
	if !mailbox.LegacyImported("queue-snapshot") {
		if loadLegacy != nil {
			steering, followUp, err = loadLegacy()
			if err != nil {
				return fail(err)
			}
		}
		for laneIndex, lane := range [][]QueuedItem{steering, followUp} {
			for index, item := range lane {
				data, err := json.Marshal(queueLaneRecords([]QueuedItem{item})[0])
				if err != nil {
					return fail(err)
				}
				id := item.InputID
				if id == "" {
					sum := sha256.Sum256(append([]byte(fmt.Sprintf("%s:%d:%d:", store.Path, laneIndex, index)), data...))
					id = fmt.Sprintf("legacy-queue:%x", sum)
				}
				input := core.Input{ID: id, Kind: "queue", Lane: []Lane{LaneSteering, LaneFollowUp}[laneIndex].String(), Message: data}
				lane[index].InputID = id
				if err := mailbox.Accept(&input); err != nil {
					return fail(err)
				}
			}
		}
		if err := mailbox.MarkLegacyImported("queue-snapshot"); err != nil {
			return fail(err)
		}
	}
	pending := make(map[string]core.Input)
	for _, input := range mailbox.Pending() {
		if input.Kind == "queue" {
			pending[input.ID] = input
		}
	}
	seen := make(map[string]bool)
	var recoveredSteering, recoveredFollowUp []QueuedItem
	appendInput := func(input core.Input) error {
		var record WorkerQueueItemRecord
		if err := json.Unmarshal(input.Message, &record); err != nil {
			return fmt.Errorf("decode mailbox input %s: %w", input.ID, err)
		}
		item := queueItemFromRecord(record)
		item.InputID = input.ID
		if input.Lane == LaneFollowUp.String() {
			recoveredFollowUp = EnqueuePriority(recoveredFollowUp, item)
		} else {
			recoveredSteering = EnqueuePriority(recoveredSteering, item)
		}
		seen[input.ID] = true
		return nil
	}
	for _, lane := range [][]QueuedItem{steering, followUp} {
		for _, item := range lane {
			if input, ok := pending[item.InputID]; ok {
				if !seen[item.InputID] {
					if err := appendInput(input); err != nil {
						return fail(err)
					}
				}
			}
		}
	}
	for _, input := range mailbox.Pending() {
		if input.Kind == "queue" && !seen[input.ID] {
			if err := appendInput(input); err != nil {
				return fail(err)
			}
		}
	}
	steering, followUp = recoveredSteering, recoveredFollowUp
	return mailbox, steering, followUp, nil
}

type mailboxInboxNotice struct {
	Notice      core.InboxNotice `json:"notice"`
	WithoutWake bool             `json:"withoutWake,omitempty"`
	ArrivedAtMS uint64           `json:"arrivedAtMs,omitempty"`
}

// restoreInboxMailbox imports pending agent inputs into the live inbox before creation is published.
func restoreInboxMailbox(mailbox *core.Mailbox, engine *AgentSessionEngine, store *SessionFile, steering, followUp []QueuedItem) ([]QueuedItem, []QueuedItem, error) {
	if mailbox == nil || engine == nil || store.Path == "" {
		return steering, followUp, nil
	}
	dir := core.SessionArtifactDirForLog(store.Path)
	if dir == nil {
		return nil, nil, fmt.Errorf("missing inbox directory")
	}
	if !mailbox.LegacyImported("inbox-journal") {
		legacy, err := core.ReadLegacySessionInbox(*dir)
		if err != nil {
			return nil, nil, err
		}
		var transcript []SessionStoreEntry
		if len(legacy) > 0 {
			full, err := OpenSessionFile(store.Path)
			if err != nil {
				return nil, nil, err
			}
			transcript = full.Entries
		}
		read := make(map[string]bool)
		for _, row := range transcript {
			var message struct {
				Role string `json:"role"`
			}
			if row.Type != "message" || json.Unmarshal(row.Fields["message"], &message) != nil || message.Role != "toolResult" {
				continue
			}
			var ids []string
			if json.Unmarshal(row.Fields["inputIds"], &ids) == nil {
				for _, id := range ids {
					read[id] = true
				}
			}
		}
		for _, message := range legacy {
			meta, _ := message.Meta.(map[string]any)
			id := ""
			if message.Class == core.InboxClassAgentMessage {
				id, _ = meta["id"].(string)
			}
			if message.Class == core.InboxClassHeartbeat {
				id, _ = meta["mailboxInputId"].(string)
			}
			if id == "" {
				sum := sha256.Sum256([]byte(store.Path + ":" + message.ID))
				id = fmt.Sprintf("legacy-inbox:%x", sum)
			}
			if read[id] || mailbox.Withdrawn(id) {
				continue
			}
			notice := core.InboxNotice{Class: message.Class, Sender: message.Sender, Text: message.Text, Meta: message.Meta}
			data, err := json.Marshal(mailboxInboxNotice{Notice: notice, WithoutWake: true, ArrivedAtMS: message.ArrivedAtMS})
			if err != nil {
				return nil, nil, err
			}
			input := core.Input{ID: id, Kind: "inbox", Lane: LaneSteering.String(), Message: data}
			if err := mailbox.RestoreLegacyUnread(input); err != nil {
				return nil, nil, err
			}
		}
		if err := mailbox.MarkLegacyImported("inbox-journal"); err != nil {
			return nil, nil, err
		}
	}
	var inputs []core.Input
	for _, input := range mailbox.Pending() {
		if input.Kind == "inbox" {
			inputs = append(inputs, input)
		}
	}
	if len(inputs) == 0 {
		return steering, followUp, nil
	}
	inbox := engine.sessionInboxForDir(*dir)
	waiting := make(map[string]bool)
	for _, message := range inbox.WaitingMessages() {
		meta, _ := message.Meta.(map[string]any)
		id := message.MailboxID
		if id == "" {
			id, _ = meta["id"].(string)
		}
		if id == "" && message.Class == core.InboxClassHeartbeat {
			id, _ = meta["mailboxInputId"].(string)
		}
		if id != "" {
			waiting[id] = true
		}
	}
	queued := make(map[string]bool)
	for _, lane := range [][]QueuedItem{steering, followUp} {
		for _, item := range lane {
			for _, id := range item.InputIDs {
				queued[id] = true
			}
		}
	}
	needWake := false
	wakeLane := LaneSteering
	for _, input := range inputs {
		var saved mailboxInboxNotice
		if err := json.Unmarshal(input.Message, &saved); err != nil {
			return nil, nil, fmt.Errorf("decode inbox input %s: %w", input.ID, err)
		}
		if !waiting[input.ID] {
			saved.Notice.MailboxID = input.ID
			at := saved.ArrivedAtMS
			if at == 0 {
				at = core.NowMillis()
			}
			inbox.Push(saved.Notice, at)
		}
		if !queued[input.ID] && !mailbox.Notified(input.ID) && !saved.WithoutWake && saved.Notice.Priority() != core.InboxPriorityLow {
			needWake = true
			if input.Lane == LaneFollowUp.String() {
				wakeLane = LaneFollowUp
			}
		}
	}
	if needWake {
		batch := undeliveredInboxMessages(mailbox, inbox.WaitingMessages())
		engine.setInboxArrivalBatch(inbox, batch)
		preview, text := core.ArrivalNotice(batch, len(batch))
		text = core.AppendInboxPriorityDetails(text, batch)
		custom, err := json.Marshal(core.CreateInboxNoticeRow(text, types.InboxNoticeClassArrival, core.NowMillis()))
		if err != nil {
			return nil, nil, err
		}
		item := QueuedItem{InputIDs: inboxMailboxIDs(mailbox, batch), Message: text, Priority: PriorityBackground, Preview: &preview, CustomMessage: custom, QueueKey: inboxStringPtr(InboxArrivalQueueKey), Policy: TurnInjected}
		steering = removeInboxRows(steering, InboxArrivalQueueKey)
		followUp = removeInboxRows(followUp, InboxArrivalQueueKey)
		if wakeLane == LaneFollowUp {
			followUp = EnqueuePriority(followUp, item)
		} else {
			steering = EnqueuePriority(steering, item)
		}
	}
	return steering, followUp, nil
}

// acceptInboxInputLocked requires recoveryMu and the core lock.
func (w *Worker) acceptInboxInputLocked(notice *core.InboxNotice, lane Lane, withoutWake bool) (string, bool, error) {
	if state := w.replacement.Load(); state != nil {
		return "", false, fmt.Errorf("%w: generation %d", errSessionReplacing, state.generation)
	}
	if w.mailbox == nil {
		return "", false, nil
	}
	meta, _ := notice.Meta.(map[string]any)
	id := ""
	if notice.Class == core.InboxClassAgentMessage {
		id, _ = meta["id"].(string)
		if id == "" {
			return "", false, fmt.Errorf("agent message missing input id")
		}
	} else {
		id, _ = meta["mailboxInputId"].(string)
		if id == "" {
			id = "inbox:" + uuid.NewString()
		}
		if notice.Class == core.InboxClassHeartbeat {
			copyMeta := make(map[string]any, len(meta)+1)
			for key, value := range meta {
				copyMeta[key] = value
			}
			copyMeta["mailboxInputId"] = id
			notice.Meta = copyMeta
		}
	}
	notice.MailboxID = id
	if w.mailbox.Has(id) {
		return id, true, nil
	}
	data, err := json.Marshal(mailboxInboxNotice{Notice: *notice, WithoutWake: withoutWake})
	if err != nil {
		return "", false, err
	}
	input := core.Input{ID: id, Kind: "inbox", Lane: lane.String(), Message: data}
	if err := w.mailbox.Accept(&input); err != nil {
		return "", false, err
	}
	return id, false, nil
}

// acceptQueueInputLocked requires recoveryMu and the core lock.
func (w *Worker) acceptQueueInputLocked(item *QueuedItem, lane Lane) (bool, error) {
	if state := w.replacement.Load(); state != nil {
		return false, fmt.Errorf("%w: generation %d", errSessionReplacing, state.generation)
	}
	if w.mailbox == nil {
		return false, nil
	}
	if item.InputID != "" && w.mailbox.Has(item.InputID) {
		return true, nil
	}
	data, err := json.Marshal(queueLaneRecords([]QueuedItem{*item})[0])
	if err != nil {
		return false, err
	}
	input := core.Input{ID: item.InputID, Kind: "queue", Lane: lane.String(), Message: data}
	if err := w.mailbox.Accept(&input); err != nil {
		return false, err
	}
	item.InputID = input.ID
	return false, nil
}
