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
	mu                  *sync.RWMutex
	Tokens              uint64
	ResultsSinceRelease uint64
	LastRelease         *string
}

// AgentMessage and CustomMessage are the wire-compatible loop and persistence shapes.
type AgentMessage = agent.AgentMessage
type CustomMessage = types.CustomMessage
type FileEntry = types.FileEntry
type ImageContent = agent.ImageContent

// SlashCommandRegistry is the set of names handled by the session engine.
type SlashCommandRegistry map[string]bool

func BuiltinSlashCommandRegistry() SlashCommandRegistry {
	return SlashCommandRegistry{"autonomous": true, "compact": true, "refine": true, "goal": true}
}

// CustomMessageMailbox serializes custom rows queued ahead of the next prompt.
type CustomMessageMailbox struct {
	mu   sync.Mutex
	rows []CustomMessage
}

func (m *CustomMessageMailbox) Append(row CustomMessage) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.rows = append(m.rows, row)
	m.mu.Unlock()
}
func (m *CustomMessageMailbox) AppendMany(rows []CustomMessage) {
	if m == nil || len(rows) == 0 {
		return
	}
	m.mu.Lock()
	m.rows = append(m.rows, rows...)
	m.mu.Unlock()
}
func (m *CustomMessageMailbox) Drain() []CustomMessage {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := m.rows
	m.rows = nil
	return rows
}

// compactionSummarySink is installed after session assembly by the daemon.
type compactionSummarySink struct {
	mu   sync.Mutex
	sink SummaryDeltaSink
}

type promptSegmentsLock struct {
	mu     sync.Mutex
	prompt *SessionPrompt
}
type compactionSettingsLock struct {
	mu       sync.RWMutex
	settings CompactionRuntimeSettings
}
type compactAutoRefineLock struct {
	mu    sync.Mutex
	state CompactAutoRefineState
}
type semanticEdgesLock struct {
	mu       sync.Mutex
	recorder *SemanticEdgeRecorder
}
type sideQuestionStreamLock struct {
	mu     sync.Mutex
	stream *agent.StreamFn
}

// AgentSession binds an agent loop to persistence and session-specific policy.
type AgentSession struct {
	Agent                 *agent.Agent
	Session               *SessionManager
	PromptTemplates       []PromptTemplate
	PromptSegments        *SessionPrompt
	SlashCommands         SlashCommandRegistry
	HarnessDigest         *HarnessDigestContext
	DigestPending         atomic.Bool
	Compaction            CompactionRuntimeSettings
	Plugins               *SessionPlugins
	PluginsOnce           sync.Once
	AuxiliaryModel        *AuxiliaryModelContext
	AutoRefineAllowed     bool
	RefinementSettings    *SettingsManager
	AutoRefine            AutoRefineGates
	CompactAutoRefine     *CompactAutoRefineState
	KernelState           CompactionKernelProbe
	PendingNextTurnRows   *CustomMessageMailbox
	Skills                []Skill
	SkillTelemetry        *SessionTelemetry
	ImageModelRouter      *ImageModelRouter
	CompactionSummarySink *SummaryDeltaSink
	CompactionFlight      *sync.Mutex
	RefinementsInFlight   *atomic.Uint64
	RefinementCancel      *agent.AbortController
	SemanticEdges         *SemanticEdgeRecorder
	SideQuestionStreamFn  *agent.StreamFn
	AgentDir              *string
	UsageStore            RlmChildUsageStore
	sessionMu             sync.Mutex
	promptMu              sync.Mutex
	compactionMu          sync.RWMutex
	compactAutoRefineMu   sync.Mutex
	compactionSummaryMu   sync.Mutex
	refinementCancelMu    sync.Mutex
	semanticEdgesMu       sync.Mutex
	sideQuestionStreamMu  sync.Mutex
}
