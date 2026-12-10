package daemon

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/csmoke66/beehive/internal/core"
)

// queueWireLane parses the lane spelling used by mutate_queued_message.
func queueWireLane(value any) (Lane, bool) {
	s, ok := value.(string)
	if !ok {
		return 0, false
	}
	switch s {
	case "steering":
		return LaneSteering, true
	case "followUp":
		return LaneFollowUp, true
	default:
		return 0, false
	}
}

// HandleMutateQueuedMessage applies a compare-and-swap edit to the visible queue preview.
// Rejections are returned as statuses; malformed requests return a command failure.
func (w *Worker) HandleMutateQueuedMessage(payload map[string]any) map[string]any {
	const command = "mutate_queued_message"
	if err := w.requireCreated(command); err != nil {
		return map[string]any{"success": false, "error": err.Error()}
	}
	lane, ok := queueWireLane(payload["lane"])
	if !ok {
		return map[string]any{"success": false, "error": `mutate_queued_message requires lane "steering" or "followUp"`}
	}
	indexNumber, _ := payload["index"].(json.Number)
	indexValue, err := strconv.ParseUint(indexNumber.String(), 10, 64)
	if err != nil {
		return map[string]any{"success": false, "error": "mutate_queued_message requires an index"}
	}
	mutation, ok := payload["mutation"].(map[string]any)
	if !ok {
		return map[string]any{"success": false, "error": "mutate_queued_message requires a mutation"}
	}
	kind, _ := mutation["type"].(string)
	if kind != "delete" && kind != "move" && kind != "replace" {
		return map[string]any{"success": false, "error": `mutate_queued_message requires mutation.type "delete", "move", or "replace"`}
	}
	expected, _ := payload["expectedText"].(string)
	index := -1
	if indexValue <= uint64(^uint(0)>>1) {
		index = int(indexValue)
	}
	status, changed, err := w.mutateQueueLane(lane, index, expected, mutation, kind)
	if err != nil {
		return map[string]any{"success": false, "error": "Could not persist queue mutation: " + err.Error()}
	}
	if !changed {
		return map[string]any{"success": true, "data": map[string]any{"status": status}}
	}
	w.wakeQueuedInput()
	w.emitActionUpdateFresh()
	if kind != "move" {
		w.notifyInboxWork()
	}
	return map[string]any{"success": true, "data": map[string]any{"status": status}}
}

func (w *Worker) mutateQueueLane(lane Lane, index int, expected string, mutation map[string]any, kind string) (string, bool, error) {
	w.recoveryMu.Lock()
	defer w.recoveryMu.Unlock()
	w.lockCore()
	defer w.unlockCore()
	steering := append([]QueuedItem(nil), w.Core.steeringItems()...)
	followUp := append([]QueuedItem(nil), w.Core.followUpItems()...)
	queue := &steering
	if lane == LaneFollowUp {
		queue = &followUp
	}
	var done chan TurnSettle
	if kind == "delete" && index >= 0 && index < len(*queue) {
		done = (*queue)[index].Done
		(*queue)[index].Done = nil
	}
	status := mutateQueuedLane(queue, index, expected, mutation, kind, QueuedPromptDeleted)
	if status != "applied" {
		return status, false, nil
	}
	if kind == "replace" {
		if target, ok := queueWireLane(mutation["lane"]); ok && target != lane {
			item := (*queue)[index]
			*queue = append((*queue)[:index], (*queue)[index+1:]...)
			dest := &steering
			if target == LaneFollowUp {
				dest = &followUp
			}
			*dest = EnqueuePriority(*dest, item)
		}
	}
	if journal := w.recoveryJournal; journal != nil {
		var sessionID string
		var sessionFile *string
		if w.Core.Store != nil {
			sessionID, sessionFile = w.Core.Store.Header.ID, &w.Core.Store.Path
		}
		busy := w.Core.Busy || len(steering) != 0 || len(followUp) != 0
		if err := journal.RecordQueueCheckpoint(w.Core.ActiveSessionID, sessionID, sessionFile, busy, "queue_mutated", queueLaneRecords(steering), queueLaneRecords(followUp), false); err != nil {
			return "", false, err
		}
	}
	if kind == "move" && w.mailbox != nil {
		items := steering
		if lane == LaneFollowUp {
			items = followUp
		}
		var laneIDs []string
		for _, item := range items {
			if item.InputID != "" {
				laneIDs = append(laneIDs, item.InputID)
			}
		}
		queued := make(map[string]bool, len(laneIDs))
		for _, id := range laneIDs {
			queued[id] = true
		}
		pending := w.mailbox.Pending()
		ids := make([]string, 0, len(pending))
		next := 0
		for _, input := range pending {
			if queued[input.ID] && next < len(laneIDs) {
				ids = append(ids, laneIDs[next])
				next++
			} else {
				ids = append(ids, input.ID)
			}
		}
		if next != len(laneIDs) {
			return "", false, fmt.Errorf("mailbox queue order is inconsistent")
		}
		if err := w.mailbox.Reorder(ids); err != nil {
			return "", false, err
		}
	}
	if kind == "replace" && w.mailbox != nil {
		original := w.Core.steeringItems()
		if lane == LaneFollowUp {
			original = w.Core.followUpItems()
		}
		id := original[index].InputID
		if id != "" {
			for laneIndex, items := range [][]QueuedItem{steering, followUp} {
				for _, item := range items {
					if item.InputID != id {
						continue
					}
					data, err := json.Marshal(queueLaneRecords([]QueuedItem{item})[0])
					if err != nil {
						return "", false, err
					}
					updated := core.Input{ID: id, Kind: "queue", Lane: Lane(laneIndex).String(), Message: data}
					if err := w.mailbox.Update(updated); err != nil {
						return "", false, err
					}
				}
			}
		}
	}
	if kind == "delete" && w.mailbox != nil {
		original := w.Core.steeringItems()
		if lane == LaneFollowUp {
			original = w.Core.followUpItems()
		}
		if id := original[index].InputID; id != "" {
			if err := w.mailbox.Withdraw(id); err != nil {
				return "", false, err
			}
		}
	}
	w.Core.setQueues(steering, followUp)
	w.Core.QueuedInputSuspended = false
	w.clearWithdrawnProgressNoteLocked()
	if done != nil {
		done <- TurnSettle{Kind: TurnWithdrawn, Text: QueuedPromptDeleted}
	}
	return status, true, nil
}

// mutateQueuedLane validates the exact preview observed by the client before applying a mutation.
func mutateQueuedLane(queue *[]QueuedItem, index int, expected string, mutation map[string]any, kind, deletedMessage string) string {
	lane := *queue
	if index < 0 || index >= len(lane) {
		return "rejected"
	}
	item := &lane[index]
	preview := item.Message
	if item.Preview != nil {
		preview = *item.Preview
	}
	if preview != expected {
		return "rejected"
	}
	switch kind {
	case "delete":
		if item.Done != nil {
			item.Done <- TurnSettle{Kind: TurnWithdrawn, Text: deletedMessage}
		}
		*queue = append(lane[:index], lane[index+1:]...)
	case "move":
		direction := queueIntValue(mutation["direction"])
		if direction == 0 || direction < -int64(index) || direction >= int64(len(lane)-index) {
			return "rejected"
		}
		target := index + int(direction)
		lane[index], lane[target] = lane[target], lane[index]
	case "replace":
		if len(item.CustomMessage) != 0 || item.AgentMessage != nil {
			return "rejected"
		}
		text, ok := mutation["text"].(string)
		if !ok {
			return "rejected"
		}
		item.Message = text
		item.Preview = nil
		item.QueueKey = nil
		if images, exists := mutation["images"]; exists {
			item.Images = parseQueuedImages(images)
		}
	default:
		return "rejected"
	}
	return "applied"
}

func queueIntValue(value any) int64 {
	number, _ := value.(json.Number)
	result, err := number.Int64()
	if err != nil {
		return 0
	}
	return result
}
func parseQueuedImages(value any) []PromptImage {
	payload, err := json.Marshal(map[string]any{"images": value})
	if err != nil {
		return nil
	}
	return parsePromptImages(payload)
}
