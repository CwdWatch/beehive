package daemon

import (
	"encoding/json"
	"fmt"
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
		return failureResponse(command, err.Error())
	}
	lane, ok := queueWireLane(payload["lane"])
	if !ok {
		return failureResponse(command, `mutate_queued_message requires lane "steering" or "followUp"`)
	}
	indexValue, ok := payload["index"].(float64)
	if !ok || indexValue < 0 || indexValue != float64(uint64(indexValue)) {
		return failureResponse(command, "mutate_queued_message requires an index")
	}
	mutation, ok := payload["mutation"].(map[string]any)
	if !ok {
		return failureResponse(command, "mutate_queued_message requires a mutation")
	}
	kind, _ := mutation["type"].(string)
	if kind != "delete" && kind != "move" && kind != "replace" {
		return failureResponse(command, `mutate_queued_message requires mutation.type "delete", "move", or "replace"`)
	}
	expected, _ := payload["expectedText"].(string)
	index := int(indexValue)
	status, changed := w.mutateQueueLane(lane, index, expected, mutation, kind)
	if !changed {
		return successResponse(command, map[string]any{"status": status})
	}
	w.resumeQueuedInput()
	w.checkpointQueue("queue_mutated")
	w.emitQueueActionUpdate()
	if kind != "move" {
		w.notifyWork()
	}
	return successResponse(command, map[string]any{"status": status})
}

func (w *Worker) mutateQueueLane(lane Lane, index int, expected string, mutation map[string]any, kind string) (string, bool) {
	w.coreMu.Lock()
	defer w.coreMu.Unlock()
	queue := &w.core.Steering
	if lane == LaneFollowUp {
		queue = &w.core.FollowUp
	}
	status := mutateQueuedLane(queue, index, expected, mutation, kind, QueuedPromptDeleted)
	if status != "applied" {
		return status, false
	}
	if kind == "replace" {
		if target, ok := queueWireLane(mutation["lane"]); ok && target != lane {
			item := (*queue)[index]
			*queue = append((*queue)[:index], (*queue)[index+1:]...)
			dest := &w.core.Steering
			if target == LaneFollowUp {
				dest = &w.core.FollowUp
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
		direction := intValue(mutation["direction"])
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

func intValue(value any) int {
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
func parseQueuedImages(value any) []json.RawMessage {
	raw, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]json.RawMessage, 0, len(raw))
	for _, image := range raw {
		b, err := json.Marshal(image)
		if err == nil {
			out = append(out, b)
		}
	}
	return out
}

// ResumeQueue reports the wire failure when no queued work can be resumed.
func (w *Worker) ResumeQueue() map[string]any {
	w.coreMu.Lock()
	hasQueue := len(w.core.Steering) > 0 || len(w.core.FollowUp) > 0
	w.coreMu.Unlock()
	if !hasQueue {
		return failureResponse("resume_queue", "No queued work to resume")
	}
	w.resumeQueuedInput()
	w.notifyWork()
	return successResponse("resume_queue", map[string]any{})
}

var _ = fmt.Sprintf
