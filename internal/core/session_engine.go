// Package core contains Beehive session-engine functionality.
package core

// StreamingBehavior controls how input submitted during an active turn is scheduled.
type StreamingBehavior uint8

const (
	StreamingSteer StreamingBehavior = iota
	StreamingFollowUp
)

// PromptOutcome describes how a prompt was admitted.
type PromptOutcome uint8

const (
	PromptOutcomePrompt PromptOutcome = iota
	PromptOutcomeSessionCommand
	PromptOutcomeQueued
)

// PromptOptions configures prompt admission.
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
	Images []ImageContent
}

// ImageContent is the image payload passed to the agent loop.
type ImageContent struct {
	Data     string
	MimeType string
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

// AgentSession binds an agent loop to persistence and session-specific policy.
// Subsystems are attached by the session-engine constructor and its wiring.
type AgentSession struct {
	Agent                 interface{}
	Session               interface{}
	PromptTemplates       []interface{}
	PromptSegments        interface{}
	SlashCommands         interface{}
	HarnessDigest         interface{}
	DigestPending         bool
	Compaction            interface{}
	Plugins               interface{}
	AuxiliaryModel        interface{}
	AutoRefineAllowed     bool
	RefinementSettings    interface{}
	AutoRefine            interface{}
	CompactAutoRefine     interface{}
	KernelState           interface{}
	PendingNextTurnRows   interface{}
	Skills                []interface{}
	SkillTelemetry        interface{}
	ImageModelRouter      interface{}
	CompactionSummarySink interface{}
	CompactionFlight      interface{}
	RefinementsInFlight   uint64
	RefinementCancel      interface{}
	SemanticEdges         interface{}
	SideQuestionStreamFn  interface{}
	AgentDir              string
	UsageStore            interface{}
}
