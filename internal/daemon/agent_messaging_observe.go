package daemon

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

const AgentObservePreviewMaxChars = 400
const agentObserveUnavailable = "agent_observe.context_health is unavailable; update or restart Beehive"

type AgentObserveFeatureNote func(string, string)
type LinkAgentObserveController struct {
	Link            *SupervisorLink
	ActiveSessionID string
	WorkerToken     string
	SummaryMu       *sync.Mutex
	OwnSummary      *map[string]any
	Children        *SupervisorChildSessions
	FeatureNote     AgentObserveFeatureNote
}

func NewLinkAgentObserveController(link *SupervisorLink, activeSessionID, workerToken string, summaryMu *sync.Mutex, ownSummary *map[string]any, children *SupervisorChildSessions, note AgentObserveFeatureNote) *LinkAgentObserveController {
	return &LinkAgentObserveController{Link: link, ActiveSessionID: activeSessionID, WorkerToken: workerToken, SummaryMu: summaryMu, OwnSummary: ownSummary, Children: children, FeatureNote: note}
}
func (c *LinkAgentObserveController) ownSummary() map[string]any {
	if c.SummaryMu == nil || c.OwnSummary == nil {
		return nil
	}
	c.SummaryMu.Lock()
	defer c.SummaryMu.Unlock()
	out := map[string]any{}
	for k, v := range *c.OwnSummary {
		out[k] = v
	}
	return out
}
func (c *LinkAgentObserveController) rosterAndIdentity() ([]any, FamilyIdentity, error) {
	data, err := c.Link.RequestSuccess(map[string]any{"type": "list_agent_peers", "workerToken": c.WorkerToken, "view": "family_roster"}, 5*time.Second)
	if err != nil {
		return nil, FamilyIdentity{}, err
	}
	payload, ok := data.(map[string]any)
	if !ok {
		return nil, FamilyIdentity{}, fmt.Errorf("Supervisor returned invalid agent roster")
	}
	rows, ok := payload["sessions"].([]any)
	if !ok {
		return nil, FamilyIdentity{}, fmt.Errorf("Supervisor returned invalid agent roster: missing sessions")
	}
	for _, value := range rows {
		row, ok := value.(map[string]any)
		if !ok || observeRowID(row) == "" {
			return nil, FamilyIdentity{}, fmt.Errorf("Supervisor returned invalid agent roster row")
		}
	}
	return rows, FamilyIdentityFromSummary(c.ownSummary(), c.ActiveSessionID), nil
}
func (c *LinkAgentObserveController) childActiveIDs() []string {
	if c.Children == nil {
		return nil
	}
	rows := c.Children.List()
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.ActiveSessionID != "" {
			ids = append(ids, row.ActiveSessionID)
		}
	}
	return ids
}
func (c *LinkAgentObserveController) familySummaries(scope core.AgentListScope) ([]core.AgentObserveSummary, error) {
	rows, id, err := c.rosterAndIdentity()
	if err != nil {
		return nil, err
	}
	depths := map[string]uint64{}
	if scope == core.AgentListFamilyAndDescendants {
		depths = descendantDepths(rows, id)
	}
	return summariesFromRoster(rows, id, c.childActiveIDs(), depths), nil
}
func (c *LinkAgentObserveController) currentSummary() (*core.AgentObserveSummary, bool) {
	own := c.ownSummary()
	if own == nil {
		return nil, false
	}
	rows := summariesFromRoster([]any{own}, FamilyIdentityFromSummary(own, c.ActiveSessionID), nil, nil)
	if len(rows) == 0 {
		return nil, false
	}
	return &rows[0], true
}
func (c *LinkAgentObserveController) familyTarget(target string) (core.AgentObserveSummary, error) {
	rows, err := c.familySummaries(core.AgentListNuclearFamily)
	if err != nil {
		return core.AgentObserveSummary{}, err
	}
	member, err := findObserveTarget(rows, target)
	if err != nil {
		return core.AgentObserveSummary{}, err
	}
	if member == nil {
		return core.AgentObserveSummary{}, fmt.Errorf("agent %s is not reachable", target)
	}
	return *member, nil
}
func (c *LinkAgentObserveController) requestSessionMessages(agent core.AgentObserveSummary, start int64, limit uint64, roles []string) (any, error) {
	var file any
	if agent.SessionFile != nil {
		file = *agent.SessionFile
	}
	active := ""
	if agent.ActiveSessionID != nil {
		active = *agent.ActiveSessionID
	}
	return c.Link.RequestSuccess(map[string]any{"type": "get_session_messages", "activeSessionId": active, "start": start, "limit": limit, "roles": roles, "sessionFile": file}, 30*time.Second)
}
func (c *LinkAgentObserveController) ListAgents(scope core.AgentListScope) (core.AgentObserveListResult, error) {
	rows, err := c.familySummaries(scope)
	if err != nil {
		return core.AgentObserveListResult{}, err
	}
	if scope == core.AgentListFamilyAndDescendants && c.FeatureNote != nil {
		c.FeatureNote("agent_tree", "completed")
	}
	var current core.AgentObserveSummary
	agents := make([]core.AgentObserveSummary, 0, len(rows))
	found := false
	for _, row := range rows {
		if row.IsCurrent && row.SessionID != "" {
			current = row
			found = true
			continue
		}
		if row.IsCurrent {
			continue
		}
		agents = append(agents, row)
	}
	if !found {
		own, ok := c.currentSummary()
		if !ok {
			return core.AgentObserveListResult{}, fmt.Errorf("Agent observe state is not ready for this session yet")
		}
		current = *own
	}
	return core.AgentObserveListResult{Current: current, Agents: agents}, nil
}
func (c *LinkAgentObserveController) GetAgent(target string) (*core.AgentObserveSummary, error) {
	rows, err := c.familySummaries(core.AgentListNuclearFamily)
	if err != nil {
		return nil, err
	}
	return findObserveTarget(rows, target)
}
func (c *LinkAgentObserveController) ContextHealth(minPercent *float64, minSeconds *uint64) ([]core.AgentContextHealth, error) {
	command := map[string]any{"type": "list_agent_peers", "workerToken": c.WorkerToken, "view": "context_health"}
	if minPercent != nil {
		command["minToolPercent"] = *minPercent
	}
	if minSeconds != nil {
		command["minActiveSeconds"] = *minSeconds
	}
	data, err := c.Link.RequestSuccess(command, 5*time.Second)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", agentObserveUnavailable, err)
	}
	payload, ok := data.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: supervisor returned no agents array", agentObserveUnavailable)
	}
	rows, ok := payload["agents"].([]any)
	if !ok {
		return nil, fmt.Errorf("%s: supervisor returned no agents array", agentObserveUnavailable)
	}
	out := make([]core.AgentContextHealth, 0, len(rows))
	for i, value := range rows {
		row, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: malformed agents[%d]", agentObserveUnavailable, i)
		}
		item, err := parseContextHealth(row, i)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}
func (c *LinkAgentObserveController) RecentMessages(target string, limit, maxChars uint64) (core.AgentObserveRecentMessagesResult, error) {
	agent, err := c.familyTarget(target)
	if err != nil {
		return core.AgentObserveRecentMessagesResult{}, err
	}
	data, err := c.requestSessionMessages(agent, -int64(limit), limit, []string{"*"})
	if err != nil {
		return core.AgentObserveRecentMessagesResult{}, err
	}
	payload, ok := data.(map[string]any)
	if !ok {
		return core.AgentObserveRecentMessagesResult{}, fmt.Errorf("invalid session messages response")
	}
	rows, ok := payload["messages"].([]any)
	if !ok {
		return core.AgentObserveRecentMessagesResult{}, fmt.Errorf("invalid session messages response: missing messages")
	}
	total, ok := numberUint(payload["total"])
	if !ok {
		return core.AgentObserveRecentMessagesResult{}, fmt.Errorf("invalid session messages response: missing total")
	}
	messages := make([]core.AgentObserveMessagePreview, 0, len(rows))
	for _, value := range rows {
		entry, ok := value.(map[string]any)
		if !ok {
			return core.AgentObserveRecentMessagesResult{}, fmt.Errorf("invalid session messages response: malformed message row")
		}
		message, ok := entry["message"].(map[string]any)
		if !ok {
			return core.AgentObserveRecentMessagesResult{}, fmt.Errorf("invalid session messages response: malformed message")
		}
		index, ok := numberUint(entry["index"])
		if !ok {
			return core.AgentObserveRecentMessagesResult{}, fmt.Errorf("invalid session messages response: malformed index")
		}
		text := MessagePreviewText(message)
		timestamp := messageTimestamp(message["timestamp"])
		var custom *string
		if s, ok := message["customType"].(string); ok {
			custom = &s
		}
		toolCalls := []string{}
		if blocks, ok := message["content"].([]any); ok {
			for _, value := range blocks {
				if block, ok := value.(map[string]any); ok && block["type"] == "toolCall" {
					if name := nonemptyString(block["name"]); name != "" {
						toolCalls = append(toolCalls, name)
					}
				}
			}
		}
		messages = append(messages, core.AgentObserveMessagePreview{Index: index, Role: nonemptyString(message["role"]), Timestamp: timestamp, Text: TruncateChars(text, int(maxChars)), Truncated: uint64(len([]rune(text))) > maxChars, ToolCalls: toolCalls, CustomType: custom})
	}
	return core.AgentObserveRecentMessagesResult{Agent: agent, Messages: messages, Limit: limit, MaxChars: maxChars, Truncated: total > uint64(len(rows))}, nil
}
func (c *LinkAgentObserveController) SessionMessages(target string, start int64, limit uint64, roles []string) (json.RawMessage, error) {
	agent, err := c.familyTarget(target)
	if err != nil {
		return nil, err
	}
	data, err := c.requestSessionMessages(agent, start, limit, roles)
	if err != nil {
		return nil, err
	}
	payload, ok := data.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("invalid session messages response")
	}
	RedactProviderBlockDetails(payload)
	name := ""
	if agent.SessionName != nil {
		name = *agent.SessionName
	}
	if name == "" && agent.ActiveSessionID != nil {
		name = *agent.ActiveSessionID
	}
	payload["agent"] = name
	return json.Marshal(payload)
}

func MessagePreviewText(message map[string]any) string {
	switch content := message["content"].(type) {
	case string:
		return content
	case []any:
		var b strings.Builder
		for _, v := range content {
			if block, ok := v.(map[string]any); ok {
				if text, ok := block["text"].(string); ok {
					b.WriteString(text)
				}
			}
		}
		return b.String()
	default:
		return nonemptyString(message["summary"])
	}
}
func TruncateChars(text string, maxChars int) string {
	if maxChars < 0 {
		maxChars = 0
	}
	runes := []rune(text)
	if len(runes) <= maxChars {
		return text
	}
	return string(runes[:maxChars])
}
func descendantDepths(sessions []any, id FamilyIdentity) map[string]uint64 {
	depths := map[string]uint64{}
	frontier := []map[string]any{}
	for _, v := range sessions {
		row, ok := v.(map[string]any)
		if ok && id.relationshipToRow(row) == "child" {
			frontier = append(frontier, row)
		}
	}
	depth := uint64(1)
	for len(frontier) > 0 {
		for _, row := range frontier {
			if key := observeRowID(row); key != "" {
				depths[key] = depth
			}
		}
		next := []map[string]any{}
		for _, v := range sessions {
			row, ok := v.(map[string]any)
			if !ok {
				continue
			}
			key := observeRowID(row)
			if key == "" || key == id.ActiveSessionID || depths[key] > 0 {
				continue
			}
			for _, parent := range frontier {
				activeEdge := nonemptyString(row["parentActiveSessionId"])
				sessionEdge := nonemptyString(row["parentSessionId"])
				if activeEdge != "" && activeEdge == observeRowID(parent) || sessionEdge != "" && sessionEdge == nonemptyString(parent["sessionId"]) {
					next = append(next, row)
					break
				}
			}
		}
		frontier = next
		depth++
	}
	return depths
}
func observeRowID(row map[string]any) string {
	if id := nonemptyString(row["activeSessionId"]); id != "" {
		return id
	}
	return nonemptyString(row["id"])
}
func summariesFromRoster(sessions []any, id FamilyIdentity, childIDs []string, depths map[string]uint64) []core.AgentObserveSummary {
	out := []core.AgentObserveSummary{}
	for _, value := range sessions {
		row, ok := value.(map[string]any)
		if !ok {
			continue
		}
		active := observeRowID(row)
		if active == "" {
			continue
		}
		current := active == id.ActiveSessionID
		var relationship *core.AgentFamilyRelationship
		if !current {
			for _, child := range childIDs {
				if child == active {
					v := core.AgentFamilyChild
					relationship = &v
					break
				}
			}
			if relationship == nil {
				switch id.relationshipToRow(row) {
				case "parent":
					v := core.AgentFamilyParent
					relationship = &v
				case "sibling":
					v := core.AgentFamilySibling
					relationship = &v
				case "child":
					v := core.AgentFamilyChild
					relationship = &v
				default:
					if depths[active] == 0 {
						continue
					}
				}
			}
		}
		runtime := nonemptyString(row["runtimeKind"])
		if runtime == "" {
			runtime = "top-level"
		}
		status := core.AgentFamilyIdle
		hasLive := nonemptyString(row["activeSessionId"]) != ""
		streaming, _ := row["isStreaming"].(bool)
		compacting, _ := row["isCompacting"].(bool)
		sessionActive, _ := row["isSessionActive"].(bool)
		runningTools, _ := row["isRunningTools"].(bool)
		attached, _ := numberUint(row["attachedClients"])
		if !hasLive {
			status = core.AgentFamilyInactive
		} else if nonemptyString(row["activity"]) == "working" || sessionActive {
			status = core.AgentFamilyRunning
		}
		var activity *core.AgentObserveActivity
		if hasLive {
			v := core.AgentObserveIdle
			switch {
			case streaming && runningTools:
				v = core.AgentObserveTool
			case streaming:
				v = core.AgentObserveModel
			case compacting:
				v = core.AgentObserveCompacting
			case sessionActive:
				v = core.AgentObserveBusy
			case attached > 0:
				v = core.AgentObserveUser
			}
			activity = &v
		}
		sessionName := stringPtr(row["sessionName"])
		if sessionName != nil && *sessionName == "" {
			sessionName = nil
		}
		runtimePtr := &runtime
		sessionFile := stringPtr(row["sessionFile"])
		messageCount := uintPtr(row["messageCount"])
		depth, hasDepth := depths[active]
		var depthPtr *uint64
		if hasDepth {
			depthPtr = &depth
		}
		queued := uint64(0)
		if actions, ok := row["sessionActions"].(map[string]any); ok {
			queued, _ = numberUint(actions["queuedCount"])
		}
		var aliases []string
		if values, ok := row["aliases"].([]any); ok {
			for _, value := range values {
				if alias := nonemptyString(value); alias != "" {
					aliases = append(aliases, alias)
				}
			}
		}
		var activeSessionID *string
		if hasLive {
			activeSessionID = &active
		}
		out = append(out, core.AgentObserveSummary{ActiveSessionID: activeSessionID, SessionID: nonemptyString(row["sessionId"]), SelectorAliases: aliases, SessionName: sessionName, Relationship: relationship, RuntimeKind: runtimePtr, CWD: stringPtr(row["cwd"]), Status: status, Activity: activity, IsCurrent: current, IsStreaming: streaming, IsCompacting: compacting, AttachedClients: attached, MessageCount: messageCount, QueuedCount: queued, IsSessionActive: sessionActive, ParentActiveSessionID: stringPtr(row["parentActiveSessionId"]), ParentSessionID: stringPtr(row["parentSessionId"]), RLMChildID: stringPtr(row["rlmChildId"]), FirstMessage: truncatePtr(row["firstMessage"], AgentObservePreviewMaxChars), SessionFile: sessionFile, Depth: depthPtr})
	}
	return out
}
func findObserveTarget(rows []core.AgentObserveSummary, target string) (*core.AgentObserveSummary, error) {
	for i := range rows {
		if rows[i].ActiveSessionID != nil && *rows[i].ActiveSessionID == target {
			return &rows[i], nil
		}
	}
	if target == "parent" {
		for i := range rows {
			if rows[i].Relationship != nil && *rows[i].Relationship == core.AgentFamilyParent {
				return &rows[i], nil
			}
		}
	}
	matches := []core.AgentObserveSummary{}
	for _, row := range rows {
		matched := row.ActiveSessionID != nil && selectorMatches(*row.ActiveSessionID, target) || selectorMatches(row.SessionID, target) || row.SessionName != nil && *row.SessionName == target || row.RLMChildID != nil && *row.RLMChildID == target
		for _, alias := range row.SelectorAliases {
			matched = matched || alias == target
		}
		if matched {
			matches = append(matches, row)
		}
	}
	if len(matches) > 1 {
		names := []string{}
		for _, row := range matches {
			id := row.SessionID
			if row.ActiveSessionID != nil {
				id = *row.ActiveSessionID
			}
			if row.SessionName != nil && *row.SessionName != "" {
				id += " (" + *row.SessionName + ")"
			}
			names = append(names, id)
		}
		return nil, fmt.Errorf("Ambiguous active session %q: matches %s", target, strings.Join(names, ", "))
	}
	if len(matches) == 0 {
		return nil, nil
	}
	return &matches[0], nil
}
func parseContextHealth(row map[string]any, index int) (core.AgentContextHealth, error) {
	bad := func(field string) (core.AgentContextHealth, error) {
		return core.AgentContextHealth{}, fmt.Errorf("%s: malformed agents[%d].%s", agentObserveUnavailable, index, field)
	}
	nullableString := func(k string) (*string, bool) {
		v, exists := row[k]
		if !exists {
			return nil, false
		}
		if v == nil {
			return nil, true
		}
		s, ok := v.(string)
		if !ok {
			return nil, false
		}
		return &s, true
	}
	nullableUint := func(k string) (*uint64, bool) {
		v, exists := row[k]
		if !exists {
			return nil, false
		}
		if v == nil {
			return nil, true
		}
		n, ok := numberUint(v)
		if !ok {
			return nil, false
		}
		return &n, true
	}
	active := nonemptyString(row["activeSessionId"])
	if active == "" {
		return bad("activeSessionId")
	}
	isStreaming, ok := row["isStreaming"].(bool)
	if !ok {
		return bad("isStreaming")
	}
	isCompacting, ok := row["isCompacting"].(bool)
	if !ok {
		return bad("isCompacting")
	}
	sessionID, ok := nullableString("sessionId")
	if !ok {
		return bad("sessionId")
	}
	name, ok := nullableString("sessionName")
	if !ok {
		return bad("sessionName")
	}
	parent, ok := nullableString("parentActiveSessionId")
	if !ok {
		return bad("parentActiveSessionId")
	}
	tokens, ok := nullableUint("toolOutputTokens")
	if !ok {
		return bad("toolOutputTokens")
	}
	window, ok := nullableUint("contextWindow")
	if !ok {
		return bad("contextWindow")
	}
	release, ok := nullableString("lastReleaseKind")
	if !ok {
		return bad("lastReleaseKind")
	}
	if release != nil && !strings.Contains("|last|current|tail|all|explicit|", "|"+*release+"|") {
		return bad("lastReleaseKind")
	}
	toolResults, ok := nullableUint("toolResultsSinceRelease")
	if !ok {
		return bad("toolResultsSinceRelease")
	}
	activeSeconds, ok := nullableUint("activeSecondsSinceCompaction")
	if !ok {
		return bad("activeSecondsSinceCompaction")
	}
	epoch, ok := nullableString("compactionEpoch")
	if !ok {
		return bad("compactionEpoch")
	}
	percentPtr := (*float64)(nil)
	v, exists := row["toolOutputPercent"]
	if !exists {
		return bad("toolOutputPercent")
	}
	if v != nil {
		f, ok := numberFloat(v)
		if !ok || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
			return bad("toolOutputPercent")
		}
		percentPtr = &f
	}
	var relationship *core.AgentFamilyRelationship
	relation, ok := nullableString("relationship")
	if !ok {
		return bad("relationship")
	}
	if relation != nil {
		var r core.AgentFamilyRelationship
		switch *relation {
		case "parent":
			r = core.AgentFamilyParent
		case "sibling":
			r = core.AgentFamilySibling
		case "child":
			r = core.AgentFamilyChild
		default:
			return bad("relationship")
		}
		relationship = &r
	}
	return core.AgentContextHealth{ActiveSessionID: active, SessionID: sessionID, SessionName: name, ParentActiveSessionID: parent, Relationship: relationship, IsStreaming: isStreaming, IsCompacting: isCompacting, ToolOutputTokens: tokens, ContextWindow: window, ToolOutputPercent: percentPtr, LastReleaseKind: release, ToolResultsSinceRelease: toolResults, ActiveSecondsSinceCompaction: activeSeconds, CompactionEpoch: epoch}, nil
}
func numberUint(v any) (uint64, bool) {
	switch n := v.(type) {
	case uint64:
		return n, true
	case uint32:
		return uint64(n), true
	case int:
		if n >= 0 {
			return uint64(n), true
		}
	case int64:
		if n >= 0 {
			return uint64(n), true
		}
	case float64:
		if n >= 0 && math.Trunc(n) == n && n <= math.MaxUint64 {
			return uint64(n), true
		}
	case json.Number:
		u, e := strconv.ParseUint(string(n), 10, 64)
		return u, e == nil
	}
	return 0, false
}
func numberFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case json.Number:
		f, e := n.Float64()
		return f, e == nil
	}
	return 0, false
}
func uintPtr(v any) *uint64 {
	n, ok := numberUint(v)
	if ok {
		return &n
	}
	return nil
}
func stringPtr(v any) *string {
	s, ok := v.(string)
	if ok {
		return &s
	}
	return nil
}
func truncatePtr(v any, max int) *string {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	s = TruncateChars(s, max)
	return &s
}
func messageTimestamp(v any) *uint64 {
	if n, ok := numberUint(v); ok {
		return &n
	}
	if s, ok := v.(string); ok {
		if n, ok := ISOToUnixMS(s); ok {
			return &n
		}
	}
	return nil
}
