package daemon

import (
	"encoding/json"
	"time"
)

type ReceivingSessionSummary struct {
	ActiveSessionID *string `json:"activeSessionId"`
	SessionID       string  `json:"sessionId"`
	RuntimeKind     *string `json:"runtimeKind"`
	SessionName     *string `json:"sessionName"`
}

// pendingAgentMessages counts inbox deliveries plus queued direct-route markers.
func pendingAgentMessages(waitingInboxCount int, steering, followUp []QueuedItem) int {
	count := waitingInboxCount
	for _, lane := range [][]QueuedItem{steering, followUp} {
		for _, item := range lane {
			if item.AgentMessage != nil {
				count++
			}
		}
	}
	return count
}

// agentMessageReceipt serializes the result of an accepted direct or inbox delivery.
func agentMessageReceipt(id string, target json.RawMessage, message string, lane Lane, queued bool, sender json.RawMessage) json.RawMessage {
	deliveryMode := "steer"
	if lane == LaneFollowUp {
		deliveryMode = "follow_up"
	}
	receipt := map[string]any{"id": id, "source": "agent_message", "target": json.RawMessage(target), "message": message, "deliveryMode": deliveryMode}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if queued {
		receipt["deliveryStatus"] = "queued"
		receipt["queuedAt"] = now
	} else {
		receipt["deliveryStatus"] = "delivered"
		receipt["deliveredAt"] = now
	}
	if len(sender) > 0 && string(sender) != "null" {
		receipt["from"] = json.RawMessage(sender)
	}
	encoded, _ := json.Marshal(receipt)
	return encoded
}

// receivingTarget builds the a2a delivery receipt endpoint from a session summary.
func receivingTarget(summary ReceivingSessionSummary) json.RawMessage {
	active, runtime := "", "top-level"
	if summary.ActiveSessionID != nil {
		active = *summary.ActiveSessionID
	}
	if summary.RuntimeKind != nil {
		runtime = *summary.RuntimeKind
	}
	result := struct {
		ActiveSessionID string  `json:"activeSessionId"`
		SessionID       string  `json:"sessionId"`
		RuntimeKind     string  `json:"runtimeKind"`
		SessionName     *string `json:"sessionName,omitempty"`
	}{active, summary.SessionID, runtime, nil}
	if summary.SessionName != nil && *summary.SessionName != "" {
		result.SessionName = summary.SessionName
	}
	encoded, _ := json.Marshal(result)
	return encoded
}
