package daemon

// AgentMessageInput is the receipt-relevant part of an agent message send.
type AgentMessageInput struct {
	Target, Message string
	ReceiverRole    *string
}

// AgentMessageReceipt is the normalized delivery receipt returned to the caller.
type AgentMessageReceipt struct {
	ID                string  `json:"id"`
	Target            string  `json:"target"`
	TargetSessionID   *string `json:"targetSessionId,omitempty"`
	TargetSessionName *string `json:"targetSessionName,omitempty"`
	TargetRuntimeKind *string `json:"targetRuntimeKind,omitempty"`
	Message           string  `json:"message"`
	DeliveryStatus    string  `json:"deliveryStatus"`
	DeliveryMode      string  `json:"deliveryMode"`
	ReceiverRole      string  `json:"receiverRole"`
	DeliveredAt       *string `json:"deliveredAt,omitempty"`
	QueuedAt          *string `json:"queuedAt,omitempty"`
}

// AgentFamilyMember identifies a related session and its durable aliases.
type AgentFamilyMember struct {
	Relationship string   `json:"relationship"`
	ID           string   `json:"id"`
	Name         *string  `json:"name,omitempty"`
	Aliases      []string `json:"aliases"`
}

// RLMChildIdentity mirrors a child registry's family-addressing identity.
type MessageChildIdentity struct {
	RLMChildID      string
	ActiveSessionID string
	SessionID       *string
	SessionName     string
}

// ChildMember projects one registry child into a family row.
func ChildMember(child MessageChildIdentity, name *string) AgentFamilyMember {
	aliases := []string{child.RLMChildID}
	if child.SessionID != nil && *child.SessionID != "" {
		aliases = append(aliases, *child.SessionID)
	}
	if (name == nil || *name == "") && child.SessionName != "" {
		n := child.SessionName
		name = &n
	}
	return AgentFamilyMember{Relationship: "child", ID: child.ActiveSessionID, Name: name, Aliases: aliases}
}

type agentMessageWireReceipt struct {
	Target         map[string]any `json:"target"`
	ID             string         `json:"id"`
	DeliveryStatus string         `json:"deliveryStatus"`
	DeliveryMode   string         `json:"deliveryMode"`
	DeliveredAt    *string        `json:"deliveredAt"`
	QueuedAt       *string        `json:"queuedAt"`
}

func valueString(v any) (string, bool) { s, ok := v.(string); return s, ok }
func targetString(target map[string]any, key string) *string {
	v, ok := valueString(target[key])
	if !ok {
		return nil
	}
	return &v
}

// ReceiptFromWire maps worker delivery data to the kernel-facing receipt shape.
func ReceiptFromWire(data map[string]any, input AgentMessageInput) (AgentMessageReceipt, bool) {
	id, ok := valueString(data["id"])
	if !ok {
		return AgentMessageReceipt{}, false
	}
	target, ok := data["target"].(map[string]any)
	if !ok {
		return AgentMessageReceipt{}, false
	}
	active := targetString(target, "activeSessionId")
	resolved := input.Target
	if active != nil && *active != "" {
		resolved = *active
	}
	status := "queued"
	if s, _ := valueString(data["deliveryStatus"]); s == "delivered" {
		status = "delivered"
	}
	mode := "steer"
	if s, _ := valueString(data["deliveryMode"]); s == "follow_up" {
		mode = s
	}
	return AgentMessageReceipt{ID: id, Target: resolved, TargetSessionID: targetString(target, "sessionId"), TargetSessionName: targetString(target, "sessionName"), TargetRuntimeKind: targetString(target, "runtimeKind"), Message: input.Message, DeliveryStatus: status, DeliveryMode: mode, ReceiverRole: input.ReceiverRole, DeliveredAt: targetString(data, "deliveredAt"), QueuedAt: targetString(data, "queuedAt")}, true
}
