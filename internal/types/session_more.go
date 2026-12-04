package types

import "encoding/json"

type BashExecutionMessage struct {
	Command            string  `json:"command"`
	Output             string  `json:"output"`
	ExitCode           *int64  `json:"exitCode,omitempty"`
	Cancelled          bool    `json:"cancelled"`
	Truncated          bool    `json:"truncated"`
	FullOutputPath     *string `json:"fullOutputPath,omitempty"`
	Timestamp          uint64  `json:"timestamp"`
	ExcludeFromContext *bool   `json:"excludeFromContext,omitempty"`
}
type BranchSummaryMessage struct {
	Content   string `json:"content"`
	Timestamp uint64 `json:"timestamp"`
}
type CompactionSummaryMessage struct {
	Content   string `json:"content"`
	Timestamp uint64 `json:"timestamp"`
}
type AgentMessage struct {
	Role string          `json:"role"`
	Raw  json.RawMessage `json:"-"`
}
type ThinkingLevelChangeEntry struct {
	ThinkingLevel string `json:"thinkingLevel"`
}
type ServiceTierChangeEntry struct {
	ServiceTier *ServiceTier `json:"serviceTier"`
}
type ModelChangeEntry struct {
	Provider string `json:"provider"`
	ModelID  string `json:"modelId"`
}
type ChildUsageOrigin string
type ChildUsageAttributionEntry struct {
	TargetID       string            `json:"targetId"`
	ChildUsage     Usage             `json:"childUsage"`
	AggregateUsage Usage             `json:"aggregateUsage"`
	Origin         *ChildUsageOrigin `json:"origin,omitempty"`
}
type LabelEntry struct {
	Label string `json:"label"`
}
type SessionInfoEntry struct{ Raw json.RawMessage }
type SessionState struct{ Raw json.RawMessage }
type SessionStateEntry struct{ Raw json.RawMessage }
type GitStateEntry struct{ Raw json.RawMessage }
type ToolStartedEntry struct{ Raw json.RawMessage }
type ToolProgressEntry struct{ Raw json.RawMessage }
type CustomMessageEntry struct{ Raw json.RawMessage }
type EntryBase struct {
	ID        string        `json:"id"`
	ParentID  *string       `json:"parentId,omitempty"`
	Timestamp string        `json:"timestamp"`
	Type      string        `json:"type"`
	Rest      OrderedObject `json:"-"`
}
