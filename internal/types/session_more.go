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
type CustomMessage struct {
	CustomType string          `json:"customType"`
	Content    UserContent     `json:"content"`
	Display    bool            `json:"display"`
	Details    json.RawMessage `json:"details,omitempty"`
	Timestamp  uint64          `json:"timestamp"`
	Rest       OrderedObject   `json:"-"`
}
type BranchSummaryMessage struct {
	Summary   string `json:"summary"`
	FromID    string `json:"fromId"`
	Timestamp uint64 `json:"timestamp"`
}
type CompactionSummaryMessage struct {
	Summary                 string            `json:"summary"`
	TokensBefore            uint64            `json:"tokensBefore"`
	RetainedMessageCount    *uint64           `json:"retainedMessageCount,omitempty"`
	CustomInstructions      *string           `json:"customInstructions,omitempty"`
	HarnessDigest           *string           `json:"harnessDigest,omitempty"`
	HarnessStateFingerprint *string           `json:"harnessStateFingerprint,omitempty"`
	Remote                  *RemoteCompaction `json:"remote,omitempty"`
	Timestamp               uint64            `json:"timestamp"`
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
	TargetID string  `json:"targetId"`
	Label    *string `json:"label,omitempty"`
}
type SessionInfoEntry struct {
	Name *string `json:"name,omitempty"`
}
type SessionState struct {
	Status SessionStateStatus `json:"status"`
}
type SessionStateStatus string

const (
	SessionStateStatusActive   SessionStateStatus = "active"
	SessionStateStatusArchived SessionStateStatus = "archived"
	SessionStateStatusCrash    SessionStateStatus = "crash"
)

type SessionStateEntry struct {
	State SessionState `json:"state"`
}
type GitStateEntry struct {
	Git GitContext `json:"git"`
}
type ToolStartedEntry struct {
	ToolCallID string          `json:"toolCallId"`
	ToolName   string          `json:"toolName"`
	Args       json.RawMessage `json:"args"`
}
type ToolProgressEntry struct {
	ToolCallID string `json:"toolCallId"`
	ToolName   string `json:"toolName"`
	ElapsedMs  uint64 `json:"elapsedMs"`
}
type CustomMessageEntry struct {
	CustomType string          `json:"customType"`
	Content    UserContent     `json:"content"`
	Details    json.RawMessage `json:"details,omitempty"`
	Display    bool            `json:"display"`
	Rest       OrderedObject   `json:"-"`
}
type EntryBase struct {
	ID        *string       `json:"id,omitempty"`
	ParentID  *string       `json:"parentId,omitempty"`
	Timestamp *string       `json:"timestamp,omitempty"`
	Rest      OrderedObject `json:"-"`
}
