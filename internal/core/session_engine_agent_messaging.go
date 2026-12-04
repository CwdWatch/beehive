package core

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"github.com/google/uuid"
)

const (
	AgentMessageCustomType                         = "agent_message"
	AgentMessageReceivedPreviewLabel               = "Agent message received"
	AgentMessageSource                             = "agent_message"
	AgentMessageIDPrefix                           = "agentmsg_"
	DefaultAgentMessageMaxChars                    = 16384
	DefaultAgentMessageMaxPendingPerSession        = 20
	DefaultAgentMessageRateLimitCapacity           = 3
	DefaultAgentMessageRateLimitRefillMS    uint64 = 1000
	AgentObservePreviewMaxChars                    = 240
)

var AgentMessagePriorities = [...]string{"low", "default", "medium", "high"}

type AgentContextReminderReason uint8

const (
	AgentContextReminderCompact AgentContextReminderReason = iota
	AgentContextReminderRelease
)

func (r AgentContextReminderReason) Message() string {
	switch r {
	case AgentContextReminderCompact:
		return "Context advisory: when safe, consider choosing a useful checkpoint and running a full compaction."
	case AgentContextReminderRelease:
		return "Context advisory: release tool results you no longer need with rlm.release(). Keep any results you still need."
	default:
		return ""
	}
}

type AgentFamilyRelationship uint8

const (
	AgentFamilyParent AgentFamilyRelationship = iota
	AgentFamilySibling
	AgentFamilyChild
)

func (r AgentFamilyRelationship) String() string {
	switch r {
	case AgentFamilyParent:
		return "parent"
	case AgentFamilySibling:
		return "sibling"
	case AgentFamilyChild:
		return "child"
	default:
		return ""
	}
}
func ParseAgentFamilyRelationship(value string) (AgentFamilyRelationship, bool) {
	switch value {
	case "parent":
		return AgentFamilyParent, true
	case "sibling":
		return AgentFamilySibling, true
	case "child":
		return AgentFamilyChild, true
	default:
		return 0, false
	}
}

type AgentMessageDeliveryStatus uint8

const (
	AgentMessageDelivered AgentMessageDeliveryStatus = iota
	AgentMessageQueued
)

func (s AgentMessageDeliveryStatus) String() string {
	switch s {
	case AgentMessageDelivered:
		return "delivered"
	case AgentMessageQueued:
		return "queued"
	default:
		return ""
	}
}

type AgentMessageSendInput struct {
	Target       string
	Message      string
	ReceiverRole *AgentFamilyRelationship
	Priority     string
}
type AgentMessageReceipt struct {
	ID                string
	Target            string
	TargetSessionID   *string
	TargetSessionName *string
	TargetRuntimeKind *string
	Message           string
	DeliveryStatus    AgentMessageDeliveryStatus
	DeliveryMode      *string
	ReceiverRole      *AgentFamilyRelationship
	DeliveredAt       *string
	QueuedAt          *string
}
type AgentFamilyMember struct {
	Relationship AgentFamilyRelationship
	ID           string
	Name         *string
	Aliases      []string
}

func (m AgentFamilyMember) MemberName() string {
	if m.Name != nil {
		return *m.Name
	}
	return m.ID
}
func (m AgentFamilyMember) MatchesSelector(selector string) bool {
	if m.MemberName() == selector || m.ID == selector {
		return true
	}
	for _, alias := range m.Aliases {
		if alias == selector {
			return true
		}
	}
	return false
}

type AgentMessageController interface {
	Family() ([]AgentFamilyMember, error)
	SendAgentMessage(AgentMessageSendInput) (AgentMessageReceipt, error)
	RemindContext(target string, reason AgentContextReminderReason) (AgentMessageReceipt, error)
}

type AgentMessagePromptPayload struct {
	Message, SenderName string
	FromRelationship    *AgentFamilyRelationship
}

func CreateAgentSessionMessageID() string { return AgentMessageIDPrefix + uuid.NewString() }
func IsAgentSessionMessageID(id *string) bool {
	return id != nil && strings.HasPrefix(*id, AgentMessageIDPrefix)
}
func NormalizeAgentSessionMessage(message string) (string, error) {
	return NormalizeAgentSessionMessageLimited(message, DefaultAgentMessageMaxChars)
}
func NormalizeAgentSessionMessageLimited(message string, maxChars int) (string, error) {
	trimmed := strings.TrimSpace(message)
	if trimmed == "" {
		return "", fmt.Errorf("Agent session message cannot be empty")
	}
	count := len([]rune(trimmed))
	if count > maxChars {
		return "", fmt.Errorf("Agent session message is too long: %d chars exceeds %d", count, maxChars)
	}
	return trimmed, nil
}
func AssertDirectAgentMessageTarget(target string) (string, error) {
	normalized := strings.TrimSpace(target)
	if normalized == "" {
		return "", fmt.Errorf("Agent message target cannot be empty")
	}
	if normalized == "*" || strings.EqualFold(normalized, "all") || strings.EqualFold(normalized, "broadcast") {
		return "", fmt.Errorf("Broadcast agent messaging is not supported")
	}
	return normalized, nil
}
func AssertAgentMessageQueueCapacity(unfinished, maxPending int) error {
	if unfinished >= maxPending {
		return fmt.Errorf("Target session has too many pending messages: %d unfinished, limit is %d", unfinished, maxPending)
	}
	return nil
}
func SanitizeMessageHeaderValue(value string) string {
	var out strings.Builder
	pendingSpace := false
	for _, r := range value {
		if unicode.IsSpace(r) || r == ',' || r == ':' || r == '[' || r == ']' {
			pendingSpace = true
			continue
		}
		if pendingSpace && out.Len() > 0 {
			out.WriteByte(' ')
		}
		pendingSpace = false
		out.WriteRune(r)
	}
	return out.String()
}
func CreateAgentSessionMessagePrompt(payload AgentMessagePromptPayload) string {
	sender := SanitizeMessageHeaderValue(payload.SenderName)
	if sender == "" {
		sender = "unknown"
	}
	if payload.FromRelationship != nil {
		sender = payload.FromRelationship.String() + ":" + sender
	}
	return fmt.Sprintf("[agent-message from %s]\n\n%s", sender, payload.Message)
}

type AgentSessionMessageRowPayload struct {
	ID, Prompt, Message string
	From                json.RawMessage
	FromRelationship    *AgentFamilyRelationship
	Target              json.RawMessage
	Timestamp           uint64
}

func CreateAgentSessionMessageRow(payload AgentSessionMessageRowPayload) (map[string]any, error) {
	details := map[string]any{"id": payload.ID, "message": payload.Message}
	var from any
	if err := json.Unmarshal(payload.From, &from); err != nil {
		return nil, err
	}
	details["from"] = from
	if payload.FromRelationship != nil {
		details["fromRelationship"] = payload.FromRelationship.String()
	}
	if len(payload.Target) != 0 && string(payload.Target) != "null" {
		var target any
		if err := json.Unmarshal(payload.Target, &target); err != nil {
			return nil, err
		}
		details["target"] = target
	}
	return map[string]any{"role": "custom", "customType": AgentMessageCustomType, "content": payload.Prompt, "display": true, "details": details, "timestamp": payload.Timestamp}, nil
}
func ParseAgentSessionMessagePromptID(text string) *string {
	lines := strings.Split(text, "\n")
	offset := 0
	if len(lines) > 0 && strings.HasPrefix(lines[0], "[from ") {
		offset = 1
	}
	if len(lines) <= offset+2 || lines[offset] != "Agent-to-agent message received." || lines[offset+1] != "Source: "+AgentMessageSource {
		return nil
	}
	to := offset + 2
	if len(lines) > to && strings.HasPrefix(lines[to], "From: ") {
		to++
	}
	if len(lines) <= to+1 || !strings.HasPrefix(lines[to], "To: ") || !strings.HasPrefix(lines[to+1], "Message id: ") {
		return nil
	}
	id := strings.TrimPrefix(lines[to+1], "Message id: ")
	if id == "" || !strings.HasPrefix(id, AgentMessageIDPrefix) {
		return nil
	}
	return &id
}
func receiptTargetValue(receipt AgentMessageReceipt) map[string]any {
	target := map[string]any{"activeSessionId": receipt.Target}
	if receipt.TargetSessionID != nil {
		target["sessionId"] = *receipt.TargetSessionID
	}
	if receipt.TargetSessionName != nil && *receipt.TargetSessionName != "" {
		target["sessionName"] = *receipt.TargetSessionName
	}
	if receipt.TargetRuntimeKind != nil && *receipt.TargetRuntimeKind != "" {
		target["runtimeKind"] = *receipt.TargetRuntimeKind
	}
	return target
}
func receiptValue(receipt AgentMessageReceipt) map[string]any {
	var role any
	if receipt.ReceiverRole != nil {
		role = receipt.ReceiverRole.String()
	}
	return map[string]any{"id": receipt.ID, "source": AgentMessageSource, "target": receiptTargetValue(receipt), "message": receipt.Message, "deliveryStatus": receipt.DeliveryStatus.String(), "deliveredAt": receipt.DeliveredAt, "queuedAt": receipt.QueuedAt, "deliveryMode": receipt.DeliveryMode, "receiverRole": role}
}

// SendAgentMessage implements role-addressed delivery and the all-family
// broadcast form, including the same validation and error wording as the host
// request handler. Broadcast failures are represented per recipient.
func SendAgentMessage(controller AgentMessageController, data map[string]any) (any, error) {
	raw, ok := data["message"].(string)
	if !ok {
		return nil, fmt.Errorf("agent_message.send message must be a string")
	}
	message, err := NormalizeAgentSessionMessage(raw)
	if err != nil {
		return nil, err
	}
	priority := "default"
	if value, exists := data["priority"]; exists {
		candidate, ok := value.(string)
		valid := false
		if ok {
			for _, allowed := range AgentMessagePriorities {
				if candidate == allowed {
					valid = true
					break
				}
			}
		}
		if !valid {
			return nil, fmt.Errorf("agent_message.send priority must be \"low\", \"default\", \"medium\", or \"high\"")
		}
		priority = candidate
	}
	if target, ok := data["target"].(string); ok {
		if target != "all" {
			return nil, fmt.Errorf("positional agent_message.send targets are not supported; use receiver_role and receiver_name")
		}
		if _, exists := data["receiver_role"]; exists {
			return nil, fmt.Errorf("agent_message.send broadcast cannot be combined with receiver_role/receiver_name")
		}
		if _, exists := data["receiver_name"]; exists {
			return nil, fmt.Errorf("agent_message.send broadcast cannot be combined with receiver_role/receiver_name")
		}
		family, err := controller.Family()
		if err != nil {
			return nil, err
		}
		receipts := make([]any, 0, len(family))
		for _, member := range family {
			role := member.Relationship
			receipt, err := controller.SendAgentMessage(AgentMessageSendInput{Target: member.ID, Message: message, ReceiverRole: &role, Priority: priority})
			if err != nil {
				receipts = append(receipts, map[string]any{"target": member.ID, "error": err.Error()})
			} else {
				receipts = append(receipts, receiptValue(receipt))
			}
		}
		return map[string]any{"receipts": receipts}, nil
	}
	roleText, ok := data["receiver_role"].(string)
	role, parsed := ParseAgentFamilyRelationship(roleText)
	if !ok || !parsed {
		return nil, fmt.Errorf("agent_message.send receiver_role must be \"parent\", \"sibling\", or \"child\"")
	}
	receiver, hasReceiver := data["receiver_name"]
	if role == AgentFamilyParent && hasReceiver && receiver != nil {
		return nil, fmt.Errorf("agent_message.send receiver_name must be omitted for parent messages")
	}
	selector := ""
	if role != AgentFamilyParent {
		name, ok := receiver.(string)
		if !ok || strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("agent_message.send receiver_name is required for sibling and child messages")
		}
		selector = strings.TrimSpace(name)
	}
	rendered := "null"
	if hasReceiver {
		if name, ok := receiver.(string); ok {
			b, _ := json.Marshal(name)
			rendered = string(b)
		} else {
			b, _ := json.Marshal(receiver)
			rendered = string(b)
		}
	}
	family, err := controller.Family()
	if err != nil {
		return nil, err
	}
	matches := make([]AgentFamilyMember, 0, 1)
	for _, member := range family {
		if member.Relationship == role && (role == AgentFamilyParent || member.MatchesSelector(selector)) {
			matches = append(matches, member)
		}
	}
	if len(matches) == 0 {
		if role == AgentFamilyParent {
			return nil, fmt.Errorf("No parent matches the current agent")
		}
		return nil, fmt.Errorf("No %s matches %s", role.String(), rendered)
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("%s selector %s is ambiguous", role.String(), rendered)
	}
	receipt, err := controller.SendAgentMessage(AgentMessageSendInput{Target: matches[0].ID, Message: message, ReceiverRole: &role, Priority: priority})
	if err != nil {
		return nil, err
	}
	return receiptValue(receipt), nil
}

// RemindAgentContext sends a fixed advisory only to an exact resident active
// session id; target aliases and whitespace normalization are not accepted.
func RemindAgentContext(controller AgentMessageController, data map[string]any) (any, error) {
	target, ok := data["target"].(string)
	if !ok || target == "" || strings.TrimSpace(target) != target {
		return nil, fmt.Errorf("agent_message.remind_context target must be an exact active session id")
	}
	reasonText, ok := data["reason"].(string)
	var reason AgentContextReminderReason
	if !ok {
		return nil, fmt.Errorf("agent_message.remind_context reason must be \"compact\" or \"release\"")
	}
	switch reasonText {
	case "compact":
		reason = AgentContextReminderCompact
	case "release":
		reason = AgentContextReminderRelease
	default:
		return nil, fmt.Errorf("agent_message.remind_context reason must be \"compact\" or \"release\"")
	}
	receipt, err := controller.RemindContext(target, reason)
	if err != nil {
		return nil, err
	}
	return receiptValue(receipt), nil
}

// RegisterAgentMessageHandlers returns the host operation table. The obsolete
// roster operation intentionally reports the migration path to agent_observe.
func RegisterAgentMessageHandlers(controller AgentMessageController) map[string]AgentObserveRequestHandler {
	return map[string]AgentObserveRequestHandler{
		"agent_message.send":           func(data map[string]any) (any, error) { return SendAgentMessage(controller, data) },
		"agent_message.remind_context": func(data map[string]any) (any, error) { return RemindAgentContext(controller, data) },
		"agent_message.list_agents": func(map[string]any) (any, error) {
			return nil, fmt.Errorf("agent_message.list_agents was removed; the family roster now lives in agent_observe.list_agents(). Restart the Python kernel to load the current skills, then call await agent_observe.list_agents()")
		},
	}
}
