package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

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
	status, ok := valueString(data["deliveryStatus"])
	if !ok || (status != "queued" && status != "delivered") {
		return AgentMessageReceipt{}, false
	}
	mode, ok := valueString(data["deliveryMode"])
	if !ok || (mode != "steer" && mode != "follow_up") {
		return AgentMessageReceipt{}, false
	}
	receiverRole := ""
	if input.ReceiverRole != nil {
		receiverRole = *input.ReceiverRole
	}
	return AgentMessageReceipt{ID: id, Target: resolved, TargetSessionID: targetString(target, "sessionId"), TargetSessionName: targetString(target, "sessionName"), TargetRuntimeKind: targetString(target, "runtimeKind"), Message: input.Message, DeliveryStatus: status, DeliveryMode: mode, ReceiverRole: receiverRole, DeliveredAt: targetString(data, "deliveredAt"), QueuedAt: targetString(data, "queuedAt")}, true
}
func (c *LinkAgentMessageController) Family() ([]core.AgentFamilyMember, error) {
	data, err := c.Link.RequestSuccess(map[string]any{"type": "list_agent_peers", "workerToken": c.WorkerToken, "view": "family_roster"}, 5*time.Second)
	if err != nil {
		return nil, err
	}
	payload, ok := data.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("Supervisor returned invalid agent peer roster")
	}
	sessions, ok := payload["sessions"].([]any)
	if !ok {
		return nil, fmt.Errorf("Supervisor returned invalid agent family roster")
	}
	identity := c.identity()
	children := []ChildRecord{}
	if c.Children != nil {
		children = c.Children.List()
	}
	var parent *core.AgentFamilyMember
	var siblings, childMembers []core.AgentFamilyMember
	for _, value := range sessions {
		row, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Supervisor returned invalid agent family roster row")
		}
		active := nonemptyString(row["activeSessionId"])
		if active == "" {
			active = nonemptyString(row["id"])
		}
		sessionID := nonemptyString(row["sessionId"])
		if active == "" {
			active = sessionID
		}
		if active == "" {
			return nil, fmt.Errorf("Supervisor returned invalid agent family roster row")
		}
		if active == c.ActiveSessionID {
			continue
		}
		name := nonemptyString(row["sessionName"])
		var memberName *string
		if name != "" {
			memberName = &name
		}
		aliases := []string{}
		if values, ok := row["aliases"].([]any); ok {
			for _, value := range values {
				if alias := nonemptyString(value); alias != "" {
					aliases = append(aliases, alias)
				}
			}
		}
		childAt := -1
		for i, child := range children {
			if child.ActiveSessionID == active || nonemptyString(row["rlmChildId"]) == child.ChildID || sessionID != "" && child.SessionID != nil && *child.SessionID == sessionID {
				childAt = i
				break
			}
		}
		if childAt >= 0 {
			child := children[childAt]
			children = append(children[:childAt], children[childAt+1:]...)
			if memberName == nil && child.SessionName != "" {
				memberName = &child.SessionName
			}
			id := child.ActiveSessionID
			if id == "" {
				id = child.ChildID
			}
			if active != id {
				id = active
			}
			aliases = append(aliases, child.ChildID)
			if child.SessionID != nil && *child.SessionID != "" {
				aliases = append(aliases, *child.SessionID)
			}
			childMembers = append(childMembers, core.AgentFamilyMember{Relationship: core.AgentFamilyChild, ID: id, Name: memberName, Aliases: aliases})
			continue
		}
		relationship := identity.relationshipToRow(row)
		if relationship == "child" {
			if alias := nonemptyString(row["rlmChildId"]); alias != "" {
				aliases = append(aliases, alias)
			}
		}
		if sessionID != "" {
			aliases = append(aliases, sessionID)
		}
		member := core.AgentFamilyMember{ID: active, Name: memberName, Aliases: aliases}
		switch relationship {
		case "parent":
			member.Relationship = core.AgentFamilyParent
			parent = &member
		case "child":
			member.Relationship = core.AgentFamilyChild
			childMembers = append(childMembers, member)
		case "sibling":
			member.Relationship = core.AgentFamilySibling
			siblings = append(siblings, member)
		}
	}
	for _, child := range children {
		id := child.ChildID
		aliases := []string{child.ChildID}
		if child.SessionID != nil && *child.SessionID != "" {
			id = *child.SessionID
			aliases = append(aliases, *child.SessionID)
		}
		if child.ActiveSessionID != "" {
			aliases = append(aliases, child.ActiveSessionID)
		}
		name := child.SessionName
		var memberName *string
		if name != "" {
			memberName = &name
		}
		childMembers = append(childMembers, core.AgentFamilyMember{Relationship: core.AgentFamilyChild, ID: id, Name: memberName, Aliases: aliases})
	}
	sort.Slice(siblings, func(i, j int) bool { return siblings[i].MemberName() < siblings[j].MemberName() })
	sort.Slice(childMembers, func(i, j int) bool { return childMembers[i].MemberName() < childMembers[j].MemberName() })
	// A parent that is not running is still the parent: address it by its durable session id and
	// the supervisor wakes it to deliver.
	if parent == nil && identity.RLMDepth > 0 && identity.ParentSessionID != "" {
		parent = &core.AgentFamilyMember{Relationship: core.AgentFamilyParent, ID: identity.ParentSessionID, Aliases: []string{identity.ParentSessionID}}
	}
	out := make([]core.AgentFamilyMember, 0, 1+len(siblings)+len(childMembers))
	if parent != nil {
		out = append(out, *parent)
	}
	out = append(out, siblings...)
	out = append(out, childMembers...)
	return out, nil
}
func (c *LinkAgentMessageController) SendAgentMessage(input core.AgentMessageSendInput) (core.AgentMessageReceipt, error) {
	if input.Target == c.ActiveSessionID {
		return core.AgentMessageReceipt{}, fmt.Errorf("Agent messaging cannot target the sending session")
	}
	if c.ObserveChildUsage != nil {
		c.ObserveChildUsage(input.Target)
	}
	if receipt, err := c.deliverDirect(input); err == nil && receipt != nil {
		return *receipt, nil
	} else if err != nil {
		return core.AgentMessageReceipt{}, err
	}
	return c.deliverViaSupervisor(input, false)
}
func (c *LinkAgentMessageController) RemindContext(target string, reason core.AgentContextReminderReason) (core.AgentMessageReceipt, error) {
	if target == c.ActiveSessionID {
		return core.AgentMessageReceipt{}, fmt.Errorf("Agent messaging cannot target the sending session")
	}
	input := core.AgentMessageSendInput{Target: target, Message: reason.Message(), Priority: "low"}
	return c.deliverViaSupervisor(input, true)
}
func (c *LinkAgentMessageController) senderBlock() map[string]any {
	summary := c.summary()
	sender := map[string]any{"activeSessionId": c.ActiveSessionID, "runtimeKind": "top-level", "clientId": "agent"}
	if summary != nil {
		for _, field := range []string{"sessionId", "sessionName", "runtimeKind", "parentActiveSessionId", "parentSessionId", "parentSessionPath"} {
			if v, ok := summary[field]; ok && v != nil {
				sender[field] = v
			}
		}
	}
	return sender
}
func (c *LinkAgentMessageController) deliverDirect(input core.AgentMessageSendInput) (*core.AgentMessageReceipt, error) {
	dialer := c.PeerDialer
	if dialer == nil {
		dialer = NewPeerDeliveryTransport
	}
	data, err := c.Link.RequestSuccess(map[string]any{"type": "get_worker_peer_transport", "workerToken": c.WorkerToken, "targetActiveSessionId": input.Target}, 5*time.Second)
	if err != nil {
		return nil, nil
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, nil
	}
	var ticket PeerTransportTicket
	if json.Unmarshal(encoded, &ticket) != nil {
		return nil, nil
	}
	transport, err := dialer(ticket)
	if err != nil {
		return nil, nil
	}
	outcome := DeliverMessageOverPeerTransport(context.Background(), ticket, input.Message, c.senderBlock(), "steer", input.Priority, transport)
	switch outcome.Kind {
	case PeerDeliveryNotEstablished:
		return nil, nil
	case PeerDeliveryLost:
		return nil, fmt.Errorf("Peer delivery to the target session was sent but not acknowledged")
	case PeerDeliveryAnswered:
		response, ok := outcome.Response.(DaemonResponse)
		if !ok {
			return nil, fmt.Errorf("Target session returned an invalid agent-message receipt")
		}
		if !response.Success {
			if response.Error != nil {
				return nil, errors.New(*response.Error)
			}
			return nil, errors.New("Agent message was not accepted")
		}
		receipt := agentReceiptFromData(response.Data, input)
		if receipt == nil {
			return nil, errors.New("Target session returned an invalid agent-message receipt")
		}
		return receipt, nil
	default:
		return nil, nil
	}
}
func (c *LinkAgentMessageController) deliverViaSupervisor(input core.AgentMessageSendInput, inboxOnly bool) (core.AgentMessageReceipt, error) {
	command := map[string]any{"type": "send_message", "targetActiveSessionId": input.Target, "message": input.Message, "fromActiveSessionId": c.ActiveSessionID, "agentOrigin": true, "priority": input.Priority}
	if inboxOnly {
		command["exactResidentOnly"] = true
		command["inboxOnly"] = true
	}
	data, err := c.Link.RequestSuccess(command, 30*time.Second)
	if err != nil {
		return core.AgentMessageReceipt{}, err
	}
	receipt := agentReceiptFromData(data, input)
	if receipt == nil {
		return core.AgentMessageReceipt{}, fmt.Errorf("Supervisor returned an invalid agent-message receipt")
	}
	return *receipt, nil
}
func agentReceiptFromData(data any, input core.AgentMessageSendInput) *core.AgentMessageReceipt {
	payload, ok := data.(map[string]any)
	if !ok {
		return nil
	}
	parsed, ok := ReceiptFromWire(payload, AgentMessageInput{Target: input.Target, Message: input.Message})
	if !ok {
		return nil
	}
	status := core.AgentMessageQueued
	if parsed.DeliveryStatus == "delivered" {
		status = core.AgentMessageDelivered
	}
	mode := parsed.DeliveryMode
	receiverRole := input.ReceiverRole
	return &core.AgentMessageReceipt{ID: parsed.ID, Target: parsed.Target, TargetSessionID: parsed.TargetSessionID, TargetSessionName: parsed.TargetSessionName, TargetRuntimeKind: parsed.TargetRuntimeKind, Message: parsed.Message, DeliveryStatus: status, DeliveryMode: &mode, ReceiverRole: receiverRole, DeliveredAt: parsed.DeliveredAt, QueuedAt: parsed.QueuedAt}
}

func NewLinkAgentMessageController(link *SupervisorLink, activeSessionID, workerToken string, ownSummary *map[string]any, summaryMu *sync.Mutex, children *SupervisorChildSessions) *LinkAgentMessageController {
	return &LinkAgentMessageController{Link: link, ActiveSessionID: activeSessionID, WorkerToken: workerToken, Summary: ownSummary, OwnSummary: summaryMu, Children: children}
}

func (c *LinkAgentMessageController) summary() map[string]any {
	if c.OwnSummary == nil || c.Summary == nil {
		return nil
	}
	c.OwnSummary.Lock()
	defer c.OwnSummary.Unlock()
	out := map[string]any{}
	for k, v := range *c.Summary {
		out[k] = v
	}
	return out
}
func (c *LinkAgentMessageController) identity() FamilyIdentity {
	return FamilyIdentityFromSummary(c.summary(), c.ActiveSessionID)
}
