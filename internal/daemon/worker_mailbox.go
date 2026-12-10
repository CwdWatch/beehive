package daemon

import (
	"encoding/json"
	"fmt"

	"github.com/csmoke66/beehive/internal/core"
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
