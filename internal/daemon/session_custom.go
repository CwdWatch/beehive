package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
)

const sessionActionRecoveryFormatVersion = 1
const (
	inboxArrivalQueueKey  = "inbox:arrival"
	inboxReminderQueueKey = "inbox:reminder"
)

// customMessageValue validates the wire CustomMessage shape and creates its durable row.
// Missing display defaults to true, while absent or null details are omitted.
func buildCustomMessageRow(message any, nowMS int64) (map[string]any, bool) {
	fields, ok := message.(map[string]any)
	if !ok {
		return nil, false
	}
	customType, ok := fields["customType"].(string)
	if !ok {
		return nil, false
	}
	content := fields["content"]
	switch content.(type) {
	case string, []any:
	default:
		return nil, false
	}
	display, ok := fields["display"].(bool)
	if !ok {
		display = true
	}
	row := map[string]any{
		"role": "custom", "customType": customType, "content": content,
		"display": display, "timestamp": nowMS,
	}
	if details, exists := fields["details"]; exists && details != nil {
		row["details"] = details
	}
	return row, true
}

func isReservedSessionCustomRow(row map[string]any) bool {
	if IsReservedChildStatusCustomType(row) {
		return true
	}
	kind, _ := row["customType"].(string)
	return kind == "inbox_notice"
}

func sessionCustomIntakeError(row map[string]any) string {
	if !isReservedSessionCustomRow(row) {
		return ""
	}
	if IsReservedChildStatusCustomType(row) {
		return ReservedIntakeError()
	}
	return "Invalid customMessage: the inbox_notice custom type is reserved for daemon-authored agent-inbox notices"
}

// RestoredSessionAction is the validated action plus its queue placement. Parsing is
// deliberately separate from mutation so callers can validate an entire snapshot first.
type RestoredSessionAction struct {
	Item     QueuedItem
	FollowUp bool
}

// restoreSessionActions validates a recovery snapshot and translates turn actions into
// queue items. It returns no partial results on failure.
func restoreSessionActions(snapshot map[string]any) ([]RestoredSessionAction, error) {
	version, ok := integerValue(snapshot["formatVersion"])
	if !ok {
		version = 0
	}
	if version != sessionActionRecoveryFormatVersion {
		return nil, fmt.Errorf("Unsupported session action recovery format version: %d", version)
	}
	actions, ok := snapshot["actions"].([]any)
	if !ok {
		return nil, fmt.Errorf("restore_actions requires a snapshot actions array")
	}
	seen := make(map[string]struct{}, len(actions))
	out := make([]RestoredSessionAction, 0, len(actions))
	for _, raw := range actions {
		action, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("restore_actions requires an action object")
		}
		id, ok := action["id"].(string)
		if !ok {
			return nil, fmt.Errorf("restore_actions requires an action id")
		}
		if _, duplicate := seen[id]; duplicate {
			return nil, fmt.Errorf("Duplicate session action id: %s", id)
		}
		seen[id] = struct{}{}
		payload, _ := action["payload"].(map[string]any)
		if payload == nil {
			payload = map[string]any{}
		}
		kind, _ := payload["kind"].(string)
		if kind == "turn" {
			records, _ := payload["records"].([]any)
			for _, entry := range records {
				record, _ := entry.(map[string]any)
				owner, _ := record["ownerActionId"].(string)
				if owner != id {
					return nil, fmt.Errorf("Session action %s has invalid delivery correlation", id)
				}
			}
		}
		if custom, ok := payload["customMessage"].(map[string]any); ok {
			if err := sessionCustomIntakeError(custom); err != "" {
				return nil, fmt.Errorf("%s (action %s)", err, id)
			}
		}
		queueKey, _ := action["queueKey"].(string)
		if queueKey == inboxArrivalQueueKey || queueKey == inboxReminderQueueKey {
			return nil, fmt.Errorf("Invalid queueKey: the inbox:arrival and inbox:reminder queue keys are reserved for daemon-authored agent-inbox notices (action %s)", id)
		}
		out = append(out, restoredActionToQueueItem(action, payload))
	}
	return out, nil
}

func restoredActionToQueueItem(action, payload map[string]any) RestoredSessionAction {
	priority := PriorityHuman
	switch action["priority"] {
	case "pinned":
		priority = PriorityPinned
	case "user":
		priority = PriorityHuman
	case nil:
		custom := payload["customMessage"] != nil
		agentID, _ := action["agentMessageId"].(string)
		source, _ := action["source"].(string)
		if custom || strings.HasPrefix(agentID, "agentmsg_") || (source != "interactive" && source != "rpc") {
			priority = PriorityBackground
		}
	default:
		priority = PriorityBackground
	}
	message, _ := payload["text"].(string)
	item := QueuedItem{Priority: priority, Message: message, QueueVisible: true, Policy: restoredTurnPolicy(rawJSON(payload))}
	if preview, ok := payload["preview"].(string); ok && preview != "" {
		item.Preview = &preview
	}
	if custom, ok := payload["customMessage"]; ok && custom != nil {
		item.CustomMessage = rawJSON(custom)
	}
	if key, ok := action["queueKey"].(string); ok {
		item.QueueKey = &key
	}
	if visible, ok := payload["queueVisible"].(bool); ok {
		item.QueueVisible = visible
	}
	delivery, _ := action["delivery"].(string)
	return RestoredSessionAction{Item: item, FollowUp: delivery != "next_turn_boundary"}
}

func rawJSON(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return encoded
}

func integerValue(value any) (int64, bool) {
	switch number := value.(type) {
	case int:
		return int64(number), true
	case int64:
		return number, true
	case uint64:
		return int64(number), number <= uint64(^uint64(0)>>1)
	case float64:
		return int64(number), number >= 0 && number == float64(int64(number))
	default:
		return 0, false
	}
}
