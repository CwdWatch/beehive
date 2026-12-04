package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"regexp"
	"strings"
)

// FamilyIdentity contains the durable aliases and explicit parent edges used by agent_message.
type FamilyIdentity struct {
	ActiveSessionID       string
	SessionID             string
	SessionFile           string
	ParentActiveSessionID string
	ParentSessionID       string
	ParentSessionPath     string
	RLMDepth              uint64
}

func nonemptyString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}
func rowDepth(row map[string]any) uint64 {
	switch depth := row["rlmDepth"].(type) {
	case uint64:
		return depth
	case uint32:
		return uint64(depth)
	case int:
		return uint64(max(depth, 0))
	case float64:
		if depth >= 0 {
			return uint64(depth)
		}
	case json.Number:
		n, _ := depth.Int64()
		if n >= 0 {
			return uint64(n)
		}
	}
	return 0
}

// FamilyIdentityFromSummary uses activeSessionID from config and the pushed summary's durable edges.
func FamilyIdentityFromSummary(summary map[string]any, activeSessionID string) FamilyIdentity {
	identity := FamilyIdentity{ActiveSessionID: activeSessionID}
	if summary == nil {
		return identity
	}
	identity.SessionID = nonemptyString(summary["sessionId"])
	identity.SessionFile = nonemptyString(summary["sessionFile"])
	identity.ParentActiveSessionID = nonemptyString(summary["parentActiveSessionId"])
	identity.ParentSessionID = nonemptyString(summary["parentSessionId"])
	if rowDepth(summary) > 0 {
		identity.ParentSessionPath = nonemptyString(summary["parentSessionPath"])
	}
	identity.RLMDepth = rowDepth(summary)
	return identity
}
func sessionFileID(path string) string {
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if !regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`).MatchString(stem) {
		return ""
	}
	return strings.ToLower(stem)
}

// SameSessionFile compares canonical session paths, then valid UUID session-file stems.
func SameSessionFile(left, right string) bool {
	if CanonicalSessionPath(left) == CanonicalSessionPath(right) {
		return true
	}
	a, b := sessionFileID(left), sessionFileID(right)
	return a != "" && a == b
}
func isTopLevel(identity FamilyIdentity) bool {
	return identity.ParentActiveSessionID == "" && identity.ParentSessionID == "" && identity.ParentSessionPath == ""
}
func (identity FamilyIdentity) relationshipToRow(row map[string]any) string {
	str := func(key string) string { return nonemptyString(row[key]) }
	depth := rowDepth(row)
	parentPath := ""
	if depth > 0 {
		parentPath = str("parentSessionPath")
	}
	parentActive := identity.ParentActiveSessionID
	parentID := identity.ParentSessionID
	parentFile := identity.ParentSessionPath
	// Parent match prefers persisted session ID, then active ID, then file alias.
	if parentID != "" && str("sessionId") == parentID {
		return "parent"
	}
	if parentActive != "" {
		active := str("activeSessionId")
		if active == "" {
			active = str("id")
		}
		if active == parentActive {
			return "parent"
		}
	}
	rowFile := str("sessionFile")
	if rowFile == "" {
		rowFile = str("sessionPath")
	}
	if parentFile != "" && rowFile != "" && SameSessionFile(rowFile, parentFile) {
		return "parent"
	}
	if identity.SessionID != "" && str("parentSessionId") == identity.SessionID {
		return "child"
	}
	if identity.ActiveSessionID != "" && str("parentActiveSessionId") == identity.ActiveSessionID {
		return "child"
	}
	if identity.SessionFile != "" && parentPath != "" && depth == identity.RLMDepth+1 && SameSessionFile(parentPath, identity.SessionFile) {
		return "child"
	}
	if isTopLevel(identity) {
		runtime := str("runtimeKind")
		if runtime != "subagent" && str("parentSessionId") == "" && str("parentActiveSessionId") == "" && parentPath == "" {
			return "sibling"
		}
		return ""
	}
	if identity.ParentSessionID != "" && str("parentSessionId") == identity.ParentSessionID {
		return "sibling"
	}
	if identity.ParentActiveSessionID != "" && str("parentActiveSessionId") == identity.ParentActiveSessionID {
		return "sibling"
	}
	if identity.ParentSessionPath != "" && parentPath != "" && depth == identity.RLMDepth && SameSessionFile(parentPath, identity.ParentSessionPath) {
		return "sibling"
	}
	return ""
}

// RelationshipTo applies the same durable edge precedence to a normalized family identity.
func (identity FamilyIdentity) RelationshipTo(row FamilyIdentity) string {
	return identity.relationshipToRow(map[string]any{"activeSessionId": row.ActiveSessionID, "sessionId": row.SessionID, "sessionFile": row.SessionFile, "parentActiveSessionId": row.ParentActiveSessionID, "parentSessionId": row.ParentSessionID, "parentSessionPath": row.ParentSessionPath, "rlmDepth": row.RLMDepth})
}

// LinkAgentMessageController implements the core agent-message interface for a worker.
type LinkAgentMessageController struct {
	Link              *SupervisorLink
	ActiveSessionID   string
	WorkerToken       string
	OwnSummary        *sync.Mutex
	Summary           *map[string]any
	Children          *SupervisorChildSessions
	PeerDialer        func(PeerTransportTicket) (PeerDeliveryTransport, error)
	ObserveChildUsage func(string)
}

// NewLinkAgentMessageController binds the worker's identity, roster cache, and child registry.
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
func (c *LinkAgentMessageController) Family() ([]core.AgentFamilyMember, error) {
	data, err := c.Link.RequestSuccess(map[string]any{"type": "list_agent_peers", "workerToken": c.WorkerToken}, 5*time.Second)
	if err != nil {
		return nil, err
	}
	payload, ok := data.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("Supervisor returned invalid agent peer roster")
	}
	sessions, _ := payload["peers"].([]any)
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
			continue
		}
		active := nonemptyString(row["activeSessionId"])
		if active == "" {
			active = nonemptyString(row["id"])
		}
		if active == "" || active == c.ActiveSessionID {
			continue
		}
		sessionID := nonemptyString(row["sessionId"])
		name := nonemptyString(row["sessionName"])
		var memberName *string
		if name != "" {
			memberName = &name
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
			id := child.ActiveSessionID
			if id == "" {
				id = child.ChildID
			}
			if active != id {
				id = active
			}
			aliases := []string{child.ChildID}
			if child.SessionID != nil && *child.SessionID != "" {
				aliases = append(aliases, *child.SessionID)
			}
			childMembers = append(childMembers, core.AgentFamilyMember{Relationship: core.AgentFamilyChild, ID: id, Name: memberName, Aliases: aliases})
			continue
		}
		relationship := identity.relationshipToRow(row)
		aliases := []string{}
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
			if alias := nonemptyString(row["rlmChildId"]); alias != "" {
				member.Aliases = append(member.Aliases, alias)
			}
			childMembers = append(childMembers, member)
		case "sibling":
			member.Relationship = core.AgentFamilySibling
			siblings = append(siblings, member)
		}
	}
	for _, child := range children {
		id := child.ActiveSessionID
		if child.SessionID != nil && *child.SessionID != "" {
			id = *child.SessionID
		}
		aliases := []string{child.ChildID}
		if child.ActiveSessionID != "" {
			aliases = append(aliases, child.ActiveSessionID)
		}
		if child.SessionID != nil && *child.SessionID != "" {
			aliases = append(aliases, *child.SessionID)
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
	if c.PeerDialer == nil {
		return nil, nil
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
	transport, err := c.PeerDialer(ticket)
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
