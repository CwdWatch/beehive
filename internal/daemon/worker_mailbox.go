package daemon

import (
	"encoding/json"
	"fmt"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
	"github.com/google/uuid"
)

// openInputMailbox recovers the mailbox before publishing the created session.
func openInputMailbox(store *SessionFile, steering, followUp []QueuedItem) (*core.Mailbox, []QueuedItem, []QueuedItem, error) {
	if store.Path == "" {
		return nil, steering, followUp, nil
	}
	mailbox, err := core.OpenMailbox(store.Path + ".mailbox")
	if err != nil {
		return nil, nil, nil, err
	}
	fail := func(err error) (*core.Mailbox, []QueuedItem, []QueuedItem, error) {
		mailbox.Close()
		return nil, nil, nil, err
	}
	full, err := OpenSessionFile(store.Path)
	if err != nil {
		return fail(err)
	}
	delivered := make(map[string]bool)
	for _, row := range full.Entries {
		var id string
		if json.Unmarshal(row.Fields["inputId"], &id) == nil && id != "" {
			delivered[id] = true
		}
		var ids []string
		if json.Unmarshal(row.Fields["inputIds"], &ids) == nil {
			for _, id := range ids {
				delivered[id] = true
			}
		}
	}
	if err := mailbox.Recover(func(id string) bool { return delivered[id] }); err != nil {
		return fail(err)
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
	for laneIndex, lane := range [][]QueuedItem{steering, followUp} {
		for _, item := range lane {
			if input, ok := pending[item.InputID]; ok {
				if !seen[item.InputID] {
					if err := appendInput(input); err != nil {
						return fail(err)
					}
				}
			} else if item.InputID == "" || !mailbox.Has(item.InputID) {
				// Legacy rows keep their original lane.
				if laneIndex == 0 {
					recoveredSteering = append(recoveredSteering, item)
				} else {
					recoveredFollowUp = append(recoveredFollowUp, item)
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
}

// restoreInboxMailbox imports pending agent inputs into the live inbox before creation is published.
func restoreInboxMailbox(mailbox *core.Mailbox, engine *AgentSessionEngine, store *SessionFile, steering, followUp []QueuedItem) ([]QueuedItem, []QueuedItem, error) {
	if mailbox == nil || engine == nil || store.Path == "" {
		return steering, followUp, nil
	}
	var inputs []core.Input
	for _, input := range mailbox.Pending() {
		if input.Kind == "inbox" {
			inputs = append(inputs, input)
		}
	}
	dir := core.SessionArtifactDirForLog(store.Path)
	if dir == nil {
		return nil, nil, fmt.Errorf("missing inbox directory")
	}
	inbox := engine.sessionInboxForDir(*dir)
	readIDs := make(map[string]bool)
	full, err := OpenSessionFile(store.Path)
	if err != nil {
		return nil, nil, err
	}
	for _, row := range full.Entries {
		if row.Type != "message" {
			continue
		}
		var message struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(row.Fields["message"], &message) != nil || message.Role != "toolResult" {
			continue
		}
		var ids []string
		if json.Unmarshal(row.Fields["inputIds"], &ids) == nil {
			for _, id := range ids {
				readIDs[id] = true
			}
		}
	}
	for _, message := range inbox.WaitingMessages() {
		meta, _ := message.Meta.(map[string]any)
		id, _ := meta["id"].(string)
		if message.Class == core.InboxClassHeartbeat {
			id, _ = meta["mailboxInputId"].(string)
		}
		if mailbox.Withdrawn(id) {
			readIDs[id] = true
		}
	}
	if err := inbox.DiscardMailboxInputIDs(readIDs); err != nil {
		return nil, nil, err
	}
	if len(inputs) == 0 {
		return steering, followUp, nil
	}
	waiting := make(map[string]bool)
	for _, message := range inbox.WaitingMessages() {
		meta, _ := message.Meta.(map[string]any)
		id, _ := meta["id"].(string)
		if message.Class == core.InboxClassHeartbeat {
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
		if queued[input.ID] {
			continue
		}
		var saved mailboxInboxNotice
		if err := json.Unmarshal(input.Message, &saved); err != nil {
			return nil, nil, fmt.Errorf("decode inbox input %s: %w", input.ID, err)
		}
		if !waiting[input.ID] {
			if _, err := inbox.PushDurable(saved.Notice, core.NowMillis()); err != nil {
				return nil, nil, fmt.Errorf("restore inbox input %s: %w", input.ID, err)
			}
		}
		if !saved.WithoutWake && saved.Notice.Priority() != core.InboxPriorityLow {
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
		text = inbox.WithPersistenceErrorClause(core.AppendInboxPriorityDetails(text, batch))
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
	if w.mailbox == nil || (notice.Class != core.InboxClassAgentMessage && notice.Class != core.InboxClassHeartbeat) {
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
			id = "heartbeat:" + uuid.NewString()
		}
		copyMeta := make(map[string]any, len(meta)+1)
		for key, value := range meta {
			copyMeta[key] = value
		}
		copyMeta["mailboxInputId"] = id
		notice.Meta = copyMeta
	}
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
