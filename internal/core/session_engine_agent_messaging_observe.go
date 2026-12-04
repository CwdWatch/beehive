package core

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

type AgentFamilyStatus uint8

const (
	AgentFamilyRunning AgentFamilyStatus = iota
	AgentFamilyIdle
	AgentFamilyInactive
)

func (s AgentFamilyStatus) String() string {
	switch s {
	case AgentFamilyRunning:
		return "running"
	case AgentFamilyIdle:
		return "idle"
	case AgentFamilyInactive:
		return "inactive"
	default:
		return ""
	}
}

type AgentObserveActivity uint8

const (
	AgentObserveTool AgentObserveActivity = iota
	AgentObserveModel
	AgentObserveCompacting
	AgentObserveBusy
	AgentObserveUser
	AgentObserveIdle
)

func (a AgentObserveActivity) String() string {
	switch a {
	case AgentObserveTool:
		return "tool"
	case AgentObserveModel:
		return "model"
	case AgentObserveCompacting:
		return "compacting"
	case AgentObserveBusy:
		return "busy"
	case AgentObserveUser:
		return "user"
	case AgentObserveIdle:
		return "idle"
	default:
		return ""
	}
}

type AgentObserveSummary struct {
	ActiveSessionID       *string                  `json:"activeSessionId,omitempty"`
	SessionID             string                   `json:"sessionId"`
	SessionName           *string                  `json:"sessionName,omitempty"`
	Relationship          *AgentFamilyRelationship `json:"-"`
	RuntimeKind           *string                  `json:"runtimeKind,omitempty"`
	CWD                   *string                  `json:"cwd,omitempty"`
	Status                AgentFamilyStatus        `json:"-"`
	Activity              *AgentObserveActivity    `json:"-"`
	IsCurrent             bool                     `json:"isCurrent"`
	IsStreaming           bool                     `json:"isStreaming"`
	IsCompacting          bool                     `json:"isCompacting"`
	AttachedClients       uint64                   `json:"attachedClients"`
	MessageCount          *uint64                  `json:"messageCount,omitempty"`
	QueuedCount           uint64                   `json:"queuedCount"`
	IsSessionActive       bool                     `json:"isSessionActive"`
	ParentActiveSessionID *string                  `json:"parentActiveSessionId,omitempty"`
	ParentSessionID       *string                  `json:"parentSessionId,omitempty"`
	RLMChildID            *string                  `json:"rlmChildId,omitempty"`
	FirstMessage          *string                  `json:"firstMessage,omitempty"`
	SessionFile           *string                  `json:"sessionFile,omitempty"`
	Depth                 *uint64                  `json:"depth,omitempty"`
}

func (s AgentObserveSummary) Value() map[string]any {
	row := map[string]any{"activeSessionId": s.ActiveSessionID, "sessionId": s.SessionID, "sessionName": s.SessionName, "runtimeKind": s.RuntimeKind, "status": s.Status.String(), "isCurrent": s.IsCurrent, "isStreaming": s.IsStreaming, "isCompacting": s.IsCompacting, "attachedClients": s.AttachedClients, "queuedCount": s.QueuedCount, "isSessionActive": s.IsSessionActive}
	if s.Relationship != nil {
		row["relationship"] = s.Relationship.String()
	}
	if s.Activity != nil {
		row["activity"] = s.Activity.String()
	}
	putOptional(row, "cwd", s.CWD)
	putOptional(row, "messageCount", s.MessageCount)
	putOptional(row, "parentActiveSessionId", s.ParentActiveSessionID)
	putOptional(row, "parentSessionId", s.ParentSessionID)
	putOptional(row, "rlmChildId", s.RLMChildID)
	putOptional(row, "firstMessage", s.FirstMessage)
	putOptional(row, "sessionFile", s.SessionFile)
	putOptional(row, "depth", s.Depth)
	return row
}
func putOptional(dst map[string]any, key string, value any) {
	switch v := value.(type) {
	case *string:
		if v != nil {
			dst[key] = *v
		}
	case *uint64:
		if v != nil {
			dst[key] = *v
		}
	}
}

type AgentObserveListResult struct {
	Current AgentObserveSummary
	Agents  []AgentObserveSummary
}
type AgentContextHealth struct {
	ActiveSessionID              string                   `json:"activeSessionId"`
	SessionID                    *string                  `json:"sessionId"`
	SessionName                  *string                  `json:"sessionName"`
	ParentActiveSessionID        *string                  `json:"parentActiveSessionId"`
	Relationship                 *AgentFamilyRelationship `json:"-"`
	IsStreaming                  bool                     `json:"isStreaming"`
	IsCompacting                 bool                     `json:"isCompacting"`
	ToolOutputTokens             *uint64                  `json:"toolOutputTokens"`
	ContextWindow                *uint64                  `json:"contextWindow"`
	ToolOutputPercent            *float64                 `json:"toolOutputPercent"`
	LastReleaseKind              *string                  `json:"lastReleaseKind"`
	ToolResultsSinceRelease      *uint64                  `json:"toolResultsSinceRelease"`
	ActiveSecondsSinceCompaction *uint64                  `json:"activeSecondsSinceCompaction"`
	CompactionEpoch              *string                  `json:"compactionEpoch"`
}

func (h AgentContextHealth) Value() map[string]any {
	row := map[string]any{"activeSessionId": h.ActiveSessionID, "sessionId": h.SessionID, "sessionName": h.SessionName, "parentActiveSessionId": h.ParentActiveSessionID, "isStreaming": h.IsStreaming, "isCompacting": h.IsCompacting, "toolOutputTokens": h.ToolOutputTokens, "contextWindow": h.ContextWindow, "toolOutputPercent": h.ToolOutputPercent, "lastReleaseKind": h.LastReleaseKind, "toolResultsSinceRelease": h.ToolResultsSinceRelease, "activeSecondsSinceCompaction": h.ActiveSecondsSinceCompaction, "compactionEpoch": h.CompactionEpoch}
	if h.Relationship != nil {
		row["relationship"] = h.Relationship.String()
	}
	return row
}

type AgentObserveRecentMessagesResult struct {
	Agent           AgentObserveSummary
	Messages        []AgentObserveMessagePreview
	Limit, MaxChars uint64
	Truncated       bool
}
type AgentObserveMessagePreview struct {
	Index      uint64   `json:"index"`
	Role       string   `json:"role"`
	Timestamp  *uint64  `json:"timestamp"`
	Text       string   `json:"text"`
	Truncated  bool     `json:"truncated"`
	ToolCalls  []string `json:"toolCalls"`
	CustomType *string  `json:"customType"`
}
type AgentListScope uint8

const (
	AgentListNuclearFamily AgentListScope = iota
	AgentListFamilyAndDescendants
)

type AgentObserveController interface {
	ListAgents(AgentListScope) (AgentObserveListResult, error)
	ContextHealth(*float64, *uint64) ([]AgentContextHealth, error)
	GetAgent(string) (*AgentObserveSummary, error)
	RecentMessages(string, uint64, uint64) (AgentObserveRecentMessagesResult, error)
	SessionMessages(string, int64, uint64, []string) (json.RawMessage, error)
}

func NormalizeObserveLimit(limit *uint64) (uint64, error) {
	value := uint64(8)
	if limit != nil {
		value = *limit
	}
	if value < 1 || value > 50 {
		return 0, fmt.Errorf("agent_observe limit must be between 1 and 50")
	}
	return value, nil
}
func NormalizeObserveMaxChars(chars *uint64) (uint64, error) {
	value := uint64(800)
	if chars != nil {
		value = *chars
	}
	if value < 80 || value > 2000 {
		return 0, fmt.Errorf("agent_observe max_chars must be between 80 and 2000")
	}
	return value, nil
}
func optionalObserveInteger(value any, label string) (*uint64, error) {
	if value == nil {
		return nil, nil
	}
	var n uint64
	switch v := value.(type) {
	case json.Number:
		parsed, e := strconv.ParseUint(string(v), 10, 64)
		if e != nil {
			return nil, fmt.Errorf("%s must be an unsigned integer when provided", label)
		}
		n = parsed
	case float64:
		if v < 0 || math.Trunc(v) != v || v > math.MaxUint64 {
			return nil, fmt.Errorf("%s must be an unsigned integer when provided", label)
		}
		n = uint64(v)
	case uint64:
		n = v
	case int:
		if v < 0 {
			return nil, fmt.Errorf("%s must be an unsigned integer when provided", label)
		}
		n = uint64(v)
	default:
		return nil, fmt.Errorf("%s must be an unsigned integer when provided", label)
	}
	return &n, nil
}
func optionalObserveNumber(value any, label string) (*float64, error) {
	if value == nil {
		return nil, nil
	}
	n, ok := value.(float64)
	if !ok {
		if i, yes := value.(json.Number); yes {
			v, e := i.Float64()
			if e == nil {
				n = v
				ok = true
			}
		}
	}
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
		return nil, fmt.Errorf("%s must be a finite nonnegative number", label)
	}
	return &n, nil
}
func firstMapValue(data map[string]any, snake, camel string) any {
	if value, ok := data[snake]; ok {
		return value
	}
	return data[camel]
}
func NormalizeContextHealthFilters(data map[string]any) (*float64, *uint64, error) {
	percent, err := optionalObserveNumber(firstMapValue(data, "min_tool_percent", "minToolPercent"), "agent_observe.context_health min_tool_percent")
	if err != nil {
		return nil, nil, err
	}
	seconds, err := optionalObserveInteger(firstMapValue(data, "min_active_seconds", "minActiveSeconds"), "agent_observe.context_health min_active_seconds")
	if err != nil {
		return nil, nil, err
	}
	return percent, seconds, nil
}
func truncateObserveText(text string, max uint64) (string, bool) {
	runes := []rune(text)
	if uint64(len(runes)) <= max {
		return text, false
	}
	return string(runes[:max]), true
}
func normalizeObserveTarget(value any) (string, error) {
	target, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("agent_observe target must be a string")
	}
	if strings.TrimSpace(target) == "" {
		return "", fmt.Errorf("agent_observe target must be a string")
	}
	return target, nil
}

// CreateAgentObserveMessagePreview converts one transcript row into a bounded,
// content-safe preview. Tool arguments and arbitrary custom details are never
// included; only tool names and custom type identifiers are exposed.
func CreateAgentObserveMessagePreview(message AgentMessage, index, maxChars uint64) AgentObserveMessagePreview {
	text := observeMessageText(message)
	text, truncated := truncateObserveText(text, maxChars)
	preview := AgentObserveMessagePreview{Index: index, Text: text, Truncated: truncated, ToolCalls: []string{}}
	switch row := message.(type) {
	case UserMessage:
		preview.Role = "user"
		preview.Timestamp = &row.Timestamp
	case AssistantMessage:
		preview.Role = "assistant"
		preview.Timestamp = &row.Timestamp
		for _, block := range row.Content {
			if call, ok := block.(ToolCall); ok {
				preview.ToolCalls = append(preview.ToolCalls, call.Name)
			}
		}
	case ToolResultMessage:
		preview.Role = "toolResult"
		preview.Timestamp = &row.Timestamp
	case BashExecutionMessage:
		preview.Role = "bashExecution"
		preview.Timestamp = &row.Timestamp
	case CustomMessage:
		preview.Role = "custom"
		preview.Timestamp = &row.Timestamp
		preview.CustomType = &row.CustomType
	case BranchSummaryMessage:
		preview.Role = "branchSummary"
		preview.Timestamp = &row.Timestamp
	case CompactionSummaryMessage:
		preview.Role = "compactionSummary"
		preview.Timestamp = &row.Timestamp
	}
	return preview
}
func observeMessageText(message AgentMessage) string {
	switch row := message.(type) {
	case UserMessage:
		return UserContentText(row.Content)
	case AssistantMessage:
		var text strings.Builder
		for _, block := range row.Content {
			switch part := block.(type) {
			case TextContent:
				text.WriteString(part.Text)
			case ThinkingContent:
				text.WriteString(part.Thinking)
			}
		}
		return text.String()
	case ToolResultMessage:
		return UserContentText(row.Content)
	case BashExecutionMessage:
		values := make([]string, 0, 2)
		if row.Command != "" {
			values = append(values, row.Command)
		}
		if row.Output != "" {
			values = append(values, row.Output)
		}
		return strings.Join(values, "\n")
	case CustomMessage:
		return UserContentText(row.Content)
	case BranchSummaryMessage:
		return row.Summary
	case CompactionSummaryMessage:
		return row.Summary
	default:
		return ""
	}
}

// AgentObserveHandlers exposes the host operations as named synchronous
// handlers. The kernel adapter can register these functions without changing
// validation or wire response shapes.
type AgentObserveRequestHandler func(map[string]any) (any, error)

func RegisterAgentObserveHandlers(controller AgentObserveController) map[string]AgentObserveRequestHandler {
	return map[string]AgentObserveRequestHandler{
		"agent_observe.list": func(data map[string]any) (any, error) {
			scope := AgentListNuclearFamily
			if data["include_descendants"] == true {
				scope = AgentListFamilyAndDescendants
			}
			list, err := controller.ListAgents(scope)
			if err != nil {
				return nil, err
			}
			agents := make([]any, 0, len(list.Agents))
			for _, agent := range list.Agents {
				agents = append(agents, agent.Value())
			}
			return map[string]any{"current": list.Current.Value(), "agents": agents}, nil
		},
		"agent_observe.context_health": func(data map[string]any) (any, error) {
			percent, seconds, err := NormalizeContextHealthFilters(data)
			if err != nil {
				return nil, err
			}
			agents, err := controller.ContextHealth(percent, seconds)
			if err != nil {
				return nil, err
			}
			rows := make([]any, 0, len(agents))
			for _, agent := range agents {
				rows = append(rows, agent.Value())
			}
			return map[string]any{"agents": rows}, nil
		},
		"agent_observe.get": func(data map[string]any) (any, error) {
			target, ok := data["target"].(string)
			if !ok {
				return nil, fmt.Errorf("agent_observe.get target must be a string")
			}
			agent, err := controller.GetAgent(target)
			if err != nil {
				return nil, err
			}
			if agent == nil {
				return nil, fmt.Errorf("agent %s is not reachable", target)
			}
			return map[string]any{"agent": agent.Value()}, nil
		},
		"agent_observe.session_messages": func(data map[string]any) (any, error) {
			target, ok := data["target"].(string)
			if !ok {
				return nil, fmt.Errorf("agent_observe.session_messages is invalid: target must be a string")
			}
			start, err := requiredObserveInt(data["start"], "start")
			if err != nil {
				return nil, fmt.Errorf("agent_observe.session_messages is invalid: %w", err)
			}
			limit, err := requiredObserveUint(data["limit"], "limit")
			if err != nil {
				return nil, fmt.Errorf("agent_observe.session_messages is invalid: %w", err)
			}
			roles := []string{}
			if raw, exists := data["roles"]; exists {
				arr, ok := raw.([]any)
				if !ok {
					return nil, fmt.Errorf("agent_observe.session_messages is invalid: roles must be an array")
				}
				for _, entry := range arr {
					role, ok := entry.(string)
					if !ok {
						return nil, fmt.Errorf("agent_observe.session_messages is invalid: roles must contain strings")
					}
					roles = append(roles, role)
				}
			}
			return controller.SessionMessages(target, start, limit, roles)
		},
		"agent_observe.recent": func(data map[string]any) (any, error) {
			target, ok := data["target"].(string)
			if !ok {
				return nil, fmt.Errorf("agent_observe.recent target must be a string")
			}
			limitValue, err := optionalObserveInteger(data["limit"], "agent_observe.recent limit")
			if err != nil {
				return nil, err
			}
			charsValue, err := optionalObserveInteger(firstMapValue(data, "max_chars", "maxChars"), "agent_observe.recent max_chars")
			if err != nil {
				return nil, err
			}
			limit, err := NormalizeObserveLimit(limitValue)
			if err != nil {
				return nil, err
			}
			chars, err := NormalizeObserveMaxChars(charsValue)
			if err != nil {
				return nil, err
			}
			recent, err := controller.RecentMessages(target, limit, chars)
			if err != nil {
				return nil, err
			}
			messages := make([]any, 0, len(recent.Messages))
			for _, message := range recent.Messages {
				messages = append(messages, map[string]any{"index": message.Index, "role": message.Role, "timestamp": message.Timestamp, "text": message.Text, "truncated": message.Truncated, "toolCalls": nilIfEmpty(message.ToolCalls), "customType": message.CustomType})
			}
			return map[string]any{"agent": recent.Agent.Value(), "messages": messages, "limit": recent.Limit, "maxChars": recent.MaxChars, "truncated": recent.Truncated}, nil
		},
	}
}
func nilIfEmpty(values []string) any {
	if len(values) == 0 {
		return nil
	}
	return values
}
func requiredObserveUint(value any, label string) (uint64, error) {
	parsed, err := optionalObserveInteger(value, label)
	if err != nil {
		return 0, err
	}
	if parsed == nil {
		return 0, fmt.Errorf("%s is required", label)
	}
	return *parsed, nil
}
func requiredObserveInt(value any, label string) (int64, error) {
	if number, ok := value.(json.Number); ok {
		v, err := strconv.ParseInt(string(number), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%s must be an integer", label)
		}
		return v, nil
	}
	if number, ok := value.(float64); ok && math.Trunc(number) == number && number >= math.MinInt64 && number <= math.MaxInt64 {
		return int64(number), nil
	}
	if number, ok := value.(int64); ok {
		return number, nil
	}
	return 0, fmt.Errorf("%s must be an integer", label)
}
