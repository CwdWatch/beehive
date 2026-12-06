package daemon

import (
	"encoding/json"
	"strings"
)

type AgentMessage = json.RawMessage

func MessageText(message json.RawMessage) string {
	var v struct {
		Content json.RawMessage `json:"content"`
	}
	_ = json.Unmarshal(message, &v)
	return ContentToText(v.Content)
}
func ContentToText(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var blocks []json.RawMessage
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var texts []string
	for _, block := range blocks {
		var fields map[string]json.RawMessage
		if json.Unmarshal(block, &fields) != nil || rawStringValue(fields["type"]) != "text" {
			continue
		}
		var text *string
		if json.Unmarshal(fields["text"], &text) == nil && text != nil {
			texts = append(texts, *text)
		}
	}
	return strings.Join(texts, " ")
}
func MessageRole(message json.RawMessage) string {
	var v struct {
		Role string `json:"role"`
	}
	_ = json.Unmarshal(message, &v)
	if v.Role == "" {
		return ""
	}
	return v.Role
}
func MessageTimestampMS(message json.RawMessage) *uint64 {
	var v struct {
		Timestamp *uint64 `json:"timestamp"`
	}
	_ = json.Unmarshal(message, &v)
	return v.Timestamp
}

type ContextHealthSnapshot struct {
	ToolOutputTokens        *uint64 `json:"toolOutputTokens,omitempty"`
	ToolResultsSinceRelease *uint64 `json:"toolResultsSinceRelease,omitempty"`
	LastReleaseKind         *string `json:"lastReleaseKind,omitempty"`
	ActiveMsSinceCompaction uint64  `json:"activeMsSinceCompaction"`
	AccruingAsOfMs          *uint64 `json:"accruingAsOfMs,omitempty"`
	CompactionEpoch         *string `json:"compactionEpoch,omitempty"`
}
type QueueLaneIndices struct {
	Steering []int `json:"steering,omitempty"`
	FollowUp []int `json:"followUp,omitempty"`
}

func (q QueueLaneIndices) IsEmpty() bool { return len(q.Steering) == 0 && len(q.FollowUp) == 0 }

func (q QueueLaneIndices) IsZero() bool { return q.IsEmpty() }

type SessionActionActive struct {
	Kind  string  `json:"kind"`
	Phase string  `json:"phase"`
	Label *string `json:"label,omitempty"`
}
type SessionActionSnapshot struct {
	QueuedCount     uint32               `json:"queuedCount"`
	Steering        []string             `json:"steering"`
	FollowUps       []string             `json:"followUps"`
	RlmChildStatus  QueueLaneIndices     `json:"rlmChildStatus,omitzero"`
	InjectedPrompts QueueLaneIndices     `json:"injectedPrompts,omitzero"`
	InboxNotice     QueueLaneIndices     `json:"inboxNotice,omitzero"`
	Active          *SessionActionActive `json:"active,omitempty"`
}
type SessionSummary struct {
	ID                          string                 `json:"id"`
	Lifecycle                   string                 `json:"lifecycle"`
	Activity                    string                 `json:"activity"`
	IsSessionActive             bool                   `json:"isSessionActive"`
	HasRegisteredCronJob        *bool                  `json:"hasRegisteredCronJob,omitempty"`
	LastActivityAt              *string                `json:"lastActivityAt,omitempty"`
	RlmDepth                    *uint32                `json:"rlmDepth,omitempty"`
	ActiveSessionID             *string                `json:"activeSessionId,omitempty"`
	SessionID                   string                 `json:"sessionId"`
	SessionFile                 *string                `json:"sessionFile,omitempty"`
	SessionName                 *string                `json:"sessionName,omitempty"`
	Cwd                         string                 `json:"cwd"`
	ThinkingLevel               *string                `json:"thinkingLevel,omitempty"`
	IsStreaming                 bool                   `json:"isStreaming"`
	IsCompacting                bool                   `json:"isCompacting"`
	IsQuotaParked               *bool                  `json:"isQuotaParked,omitempty"`
	IsBashRunning               *bool                  `json:"isBashRunning,omitempty"`
	IsRunningTools              bool                   `json:"isRunningTools"`
	HasRunningSubagents         bool                   `json:"hasRunningSubagents"`
	BackgroundWakesPausedUnread *uint32                `json:"backgroundWakesPausedUnread,omitempty"`
	AttachedClients             uint32                 `json:"attachedClients"`
	MessageCount                uint32                 `json:"messageCount"`
	SessionActions              SessionActionSnapshot  `json:"sessionActions"`
	StreamingMessage            json.RawMessage        `json:"streamingMessage,omitempty"`
	Created                     *string                `json:"created,omitempty"`
	Modified                    *string                `json:"modified,omitempty"`
	FirstMessage                *string                `json:"firstMessage,omitempty"`
	ProgressNote                *string                `json:"progressNote,omitempty"`
	ToolUseCount                *uint64                `json:"toolUseCount,omitempty"`
	ContextHealth               *ContextHealthSnapshot `json:"contextHealth,omitempty"`
	ParentSessionPath           *string                `json:"parentSessionPath,omitempty"`
	ParentActiveSessionID       *string                `json:"parentActiveSessionId,omitempty"`
	ParentSessionID             *string                `json:"parentSessionId,omitempty"`
	RlmChildID                  *string                `json:"rlmChildId,omitempty"`
	Usage                       json.RawMessage        `json:"usage,omitempty"`
	WorkerState                 *string                `json:"workerState,omitempty"`
	WorkerPid                   *uint32                `json:"workerPid,omitempty"`
	RosterDeltaSequence         *uint64                `json:"rosterDeltaSequence,omitempty"`
	WorkerInstanceID            *string                `json:"workerInstanceId,omitempty"`
	Model                       json.RawMessage        `json:"model,omitempty"`
	ModelFallbackMessage        *string                `json:"modelFallbackMessage,omitempty"`
	RuntimeKind                 *string                `json:"runtimeKind,omitempty"`
	UnfinishedActionCount       *uint32                `json:"unfinishedActionCount,omitempty"`
	AnthropicWarningShown       *bool                  `json:"anthropicWarningShown,omitempty"`
}
type AgentConnectionState struct {
	ActiveSessionID         *string               `json:"activeSessionId,omitempty"`
	Cwd                     string                `json:"cwd"`
	Model                   json.RawMessage       `json:"model,omitempty"`
	ThinkingLevel           string                `json:"thinkingLevel"`
	ServiceTier             string                `json:"serviceTier"`
	AvailableThinkingLevels []string              `json:"availableThinkingLevels"`
	IsStreaming             bool                  `json:"isStreaming"`
	IsCompacting            bool                  `json:"isCompacting"`
	IsBashRunning           bool                  `json:"isBashRunning"`
	RetryAttempt            uint32                `json:"retryAttempt"`
	SteeringMode            string                `json:"steeringMode"`
	FollowUpMode            string                `json:"followUpMode"`
	SessionFile             *string               `json:"sessionFile,omitempty"`
	SessionID               string                `json:"sessionId"`
	SessionName             *string               `json:"sessionName,omitempty"`
	SessionDir              *string               `json:"sessionDir,omitempty"`
	LeafID                  *string               `json:"leafId,omitempty"`
	AutoCompactionEnabled   bool                  `json:"autoCompactionEnabled"`
	MessageCount            uint32                `json:"messageCount"`
	SessionActions          SessionActionSnapshot `json:"sessionActions"`
	CompactionCount         uint32                `json:"compactionCount"`
	Goal                    json.RawMessage       `json:"goal"`
	ScopedModels            []json.RawMessage     `json:"scopedModels"`
	ActiveToolNames         []string              `json:"activeToolNames"`
	ContextUsage            json.RawMessage       `json:"contextUsage,omitempty"`
}
