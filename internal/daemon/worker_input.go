package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const invalidCustomMessage = "Invalid customMessage: expected a custom message object with a customType"

// parseCustomMessage validates the injected transcript row without silently
// degrading malformed custom messages into ordinary prompts.
func parseCustomMessage(value json.RawMessage) (json.RawMessage, error) {
	if len(value) == 0 || string(value) == "null" {
		return nil, nil
	}
	var row map[string]json.RawMessage
	if json.Unmarshal(value, &row) != nil {
		return nil, fmt.Errorf("%s", invalidCustomMessage)
	}
	var role, customType string
	if json.Unmarshal(row["role"], &role) != nil || role != "custom" || json.Unmarshal(row["customType"], &customType) != nil || customType == "" {
		return nil, fmt.Errorf("%s", invalidCustomMessage)
	}
	return append(json.RawMessage(nil), value...), nil
}

// parsePromptImages retains only image rows with both required string fields.
func parsePromptImages(payload json.RawMessage) []PromptImage {
	var envelope struct {
		Images []struct {
			Type     string  `json:"type"`
			Data     *string `json:"data"`
			MIMEType *string `json:"mimeType"`
		} `json:"images"`
	}
	if json.Unmarshal(payload, &envelope) != nil {
		return nil
	}
	images := make([]PromptImage, 0, len(envelope.Images))
	for _, image := range envelope.Images {
		if image.Type == "image" && image.Data != nil && image.MIMEType != nil {
			images = append(images, PromptImage{Data: *image.Data, MIMEType: *image.MIMEType})
		}
	}
	return images
}

// AgentDeliveryInput is the validated wire-level part of an agent delivery.
type AgentDeliveryInput struct {
	Message      string
	Priority     string
	InboxOnly    bool
	DeliveryMode string
	Sender       json.RawMessage
	SenderName   string
}

// ParseAgentDeliveryInput validates fields whose refusal order is part of the wire contract.
func ParseAgentDeliveryInput(payload json.RawMessage, paused, suspended bool) (AgentDeliveryInput, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return AgentDeliveryInput{}, fmt.Errorf("invalid payload: %w", err)
	}
	var result AgentDeliveryInput
	_ = json.Unmarshal(fields["message"], &result.Message)
	if strings.TrimSpace(result.Message) == "" {
		return result, fmt.Errorf("agent message cannot be empty")
	}
	if paused {
		return result, fmt.Errorf("Agent messages are paused.")
	}
	if suspended {
		return result, fmt.Errorf("%s", QueuedInputSuspended)
	}
	result.Priority = "default"
	if raw, ok := fields["priority"]; ok {
		if json.Unmarshal(raw, &result.Priority) != nil || (result.Priority != "low" && result.Priority != "default" && result.Priority != "medium" && result.Priority != "high") {
			return result, fmt.Errorf("priority must be \"low\", \"default\", \"medium\", or \"high\"")
		}
	}
	_ = json.Unmarshal(fields["inboxOnly"], &result.InboxOnly)
	if result.InboxOnly && result.Priority != "low" {
		return result, fmt.Errorf("Inbox-only agent messages must use low priority")
	}
	result.DeliveryMode = "steer"
	var mode string
	if json.Unmarshal(fields["deliveryMode"], &mode) == nil && mode == "follow_up" {
		result.DeliveryMode = mode
	}
	result.Sender = append(json.RawMessage(nil), fields["sender"]...)
	var sender map[string]json.RawMessage
	_ = json.Unmarshal(result.Sender, &sender)
	for _, key := range []string{"sessionName", "sessionId", "activeSessionId", "clientId"} {
		var name string
		if json.Unmarshal(sender[key], &name) == nil && name != "" {
			result.SenderName = name
			break
		}
	}
	if result.SenderName == "" {
		result.SenderName = "unknown"
	}
	return result, nil
}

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
