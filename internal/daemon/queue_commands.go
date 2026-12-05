package daemon

import (
	"encoding/json"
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
	indexValue, ok := payload["index"].(float64)
	if !ok || indexValue < 0 || indexValue != float64(uint64(indexValue)) {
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
	index := int(indexValue)
	status, changed := w.mutateQueueLane(lane, index, expected, mutation, kind)
	if !changed {
		return map[string]any{"success": true, "data": map[string]any{"status": status}}
	}
	w.resumeQueuedInput()
	w.checkpointQueueRecovery(QueueCheckpoint{Operation: "queue_mutated"})
	w.emitActionUpdateFresh()
	if kind != "move" {
		w.notifyInboxWork()
	}
	return map[string]any{"success": true, "data": map[string]any{"status": status}}
}

func (w *Worker) mutateQueueLane(lane Lane, index int, expected string, mutation map[string]any, kind string) (string, bool) {
	w.Mu.Lock()
	defer w.Mu.Unlock()
	queue := &w.Core.Steering
	if lane == LaneFollowUp {
		queue = &w.Core.FollowUp
	}
	status := mutateQueuedLane(queue, index, expected, mutation, kind, QueuedPromptDeleted)
	if status != "applied" {
		return status, false
	}
	if kind == "replace" {
		if target, ok := queueWireLane(mutation["lane"]); ok && target != lane {
			item := (*queue)[index]
			*queue = append((*queue)[:index], (*queue)[index+1:]...)
			dest := &w.Core.Steering
			if target == LaneFollowUp {
				dest = &w.Core.FollowUp
			}
			*dest = EnqueuePriority(*dest, item)
		}
	}
	w.clearWithdrawnProgressNote()
	return status, true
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
		target := index + direction
		if direction == 0 || target < 0 || target >= len(lane) {
			return "rejected"
		}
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

func queueIntValue(value any) int {
	switch n := value.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	default:
		return 0
	}
}
func parseQueuedImages(value any) []PromptImage {
	payload, err := json.Marshal(map[string]any{"images": value})
	if err != nil {
		return nil
	}
	return parsePromptImages(payload)
}

// ResumeQueue reports the wire failure when no queued work can be resumed.
func (w *Worker) ResumeQueue() map[string]any {
	w.Mu.Lock()
	hasQueue := len(w.Core.Steering) > 0 || len(w.Core.FollowUp) > 0
	w.Mu.Unlock()
	if !hasQueue {
		return map[string]any{"success": false, "error": "No queued work to resume"}
	}
	w.resumeQueuedInput()
	w.notifyInboxWork()
	return map[string]any{"success": true, "data": map[string]any{}}
}
