package daemon

import (
	"encoding/json"
	"fmt"

	"github.com/csmoke66/beehive/internal/core"
)

// recoverInFlightTurn restores an interrupted turn only after its batch reached the transcript.
func recoverInFlightTurn(journal *WorkerRecoveryJournal, active string, store *SessionFile, mailbox *core.Mailbox, steering, followUp []QueuedItem) ([]QueuedItem, []QueuedItem, error) {
	if journal == nil || store == nil || mailbox == nil {
		return steering, followUp, nil
	}
	var owner WorkerRecoveryRecord
	for _, record := range journal.GetLatest() {
		if record.InFlight != nil && record.SessionID == store.Header.ID {
			owner = record
			break
		}
	}
	turn := owner.InFlight
	if turn == nil {
		return steering, followUp, nil
	}
	inputIDs := make(map[string]bool, len(turn.InputIDs))
	for _, id := range turn.InputIDs {
		inputIDs[id] = true
	}
	reached, completed := false, false
	// The active window contains the recent in-flight batch in the usual case.
	// Only hydrate the whole transcript if that batch is outside the window.
	candidate := store
	for {
		for _, row := range candidate.Branch() {
			var id string
			_ = json.Unmarshal(row.Fields["inputId"], &id)
			if inputIDs[id] {
				reached, completed = true, false
			}
			var ids []string
			if json.Unmarshal(row.Fields["inputIds"], &ids) == nil {
				for _, id := range ids {
					if inputIDs[id] {
						reached, completed = true, false
					}
				}
			}
			if reached && row.Type == "message" {
				var message struct {
					Role       string `json:"role"`
					StopReason string `json:"stopReason"`
				}
				if json.Unmarshal(row.Fields["message"], &message) == nil && message.Role == "assistant" && message.StopReason == "stop" {
					completed = true
				}
			}
		}
		if reached || candidate != store {
			break
		}
		var err error
		candidate, err = OpenSessionFile(store.Path)
		if err != nil {
			return nil, nil, err
		}
	}
	if reached && !completed {
		alreadyQueued := false
		for _, lane := range [][]QueuedItem{steering, followUp} {
			for _, item := range lane {
				if item.Message == restartContinuationPrompt {
					alreadyQueued = true
				}
			}
		}
		if !alreadyQueued && !mailbox.Has("restart-turn:"+turn.ID) {
			item := QueuedItem{InputID: "restart-turn:" + turn.ID, Message: restartContinuationPrompt, Priority: PriorityHuman, Policy: TurnDirect}
			data, err := json.Marshal(queueLaneRecords([]QueuedItem{item})[0])
			if err != nil {
				return nil, nil, err
			}
			input := core.Input{ID: item.InputID, Kind: "queue", Lane: LaneSteering.String(), Message: data}
			if err := mailbox.Accept(&input); err != nil {
				return nil, nil, fmt.Errorf("persist in-flight turn recovery: %w", err)
			}
			steering = append([]QueuedItem{item}, steering...)
		}
	}
	if err := journal.RecordTurn(owner.ActiveSessionID, store.Header.ID, &store.Path, nil, owner.ActiveSessionID == active && (len(steering) != 0 || len(followUp) != 0), "turn_recovered"); err != nil {
		return nil, nil, fmt.Errorf("persist in-flight turn settlement: %w", err)
	}
	return steering, followUp, nil
}
