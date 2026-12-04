// Package core contains Beehive session-engine functionality.
package core

import (
	"sync"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

// StreamingBehavior controls how input submitted during an active turn is scheduled.
type StreamingBehavior uint8

const (
	StreamingSteer StreamingBehavior = iota
	StreamingFollowUp
)

// PromptOutcomeKind describes how a prompt was admitted.
type PromptOutcomeKind uint8

const (
	PromptOutcomePrompt PromptOutcomeKind = iota
	PromptOutcomeSessionCommand
	PromptOutcomeQueued
)

// PromptOutcome carries the recognized session command when applicable.
type PromptOutcome struct {
	Kind           PromptOutcomeKind
	SessionCommand *SessionSlashCommand
}

// PromptOptions configures AgentSession.Prompt.
type PromptOptions struct {
	StreamingBehavior     *StreamingBehavior
	ExpandPromptTemplates *bool
	QueueIfBusy           bool
	Batch                 []PromptBatchRow
	ReturnAfterAccepted   bool
}

// PromptBatchRow is a user row co-delivered with a batched prompt.
type PromptBatchRow struct {
	Text   string
	Images []agent.ImageContent
}

// TrailingAssistantFilter selects assistant messages to remove.
type TrailingAssistantFilter uint8

const (
	TrailingAssistantAny TrailingAssistantFilter = iota
	TrailingAssistantErrorOnly
)

// ToolOutputStats summarizes visible tool-result retention.
type ToolOutputStats struct {
	Tokens              uint64
	ResultsSinceRelease uint64
	LastRelease         *string
}

// pendingNextTurnRows serializes custom rows queued for the next admitted turn.
type pendingNextTurnRows struct {
	mu   sync.Mutex
	rows []types.CustomMessage
}

// compactionSummarySink is installed after session assembly by the daemon.
type compactionSummarySink struct {
	mu   sync.Mutex
	sink SummaryDeltaSink
}

// AgentSession binds an agent loop to persistence and session-specific policy.
type AgentSession struct {
	agent                 *agent.Agent
	session               *SessionManager
	promptTemplates       []PromptTemplate
	promptSegments        *SessionPrompt
	slashCommands         SlashCommandRegistry
	harnessDigest         *HarnessDigestContext
	digestPending         atomic.Bool
	compaction            sync.RWMutex
	compactionSettings    CompactionSettings
	plugins               *SessionPlugins
	auxiliaryModel        *AuxiliaryModelContext
	autoRefineAllowed     bool
	refinementSettings    *SettingsManager
	autoRefine            AutoRefineGates
	compactAutoRefine     *CompactAutoRefineState
	kernelState           CompactionKernelProbe
	pendingNextTurnRows   *pendingNextTurnRows
	skills                []Skill
	skillTelemetry        *SessionTelemetry
	imageModelRouter      *ImageModelRouter
	compactionSummarySink compactionSummarySink
	compactionFlight      sync.Mutex
	refinementsInFlight   atomic.Uint64
	refinementCancel      agent.AbortSignal
	semanticEdges         *SemanticEdgeRecorder
	sideQuestionStreamFn  *agent.StreamFn
	agentDir              *string
	usageStore            RlmChildUsageStore
}
