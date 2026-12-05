package daemon

import (
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

// TurnAdmission specifies whether an attempt introduces a new user prompt.
type TurnAdmission uint8

const (
	FreshPrompt TurnAdmission = iota
	ContinueTurn
)

// BoundaryRun is the result of consuming turn-boundary work.
type BoundaryRun struct {
	Disposition BoundaryDisposition
	Compacted   bool
}
type BoundaryDisposition uint8

const (
	BoundaryProceed BoundaryDisposition = iota
	BoundaryStoppedForCompaction
	BoundaryCancelled
)

// TurnResult distinguishes settled turns from cancellation, queued acceptance, and errors.
type TurnResult struct {
	Kind      TurnResultKind
	Assistant any
	Err       string
}
type TurnResultKind uint8

const (
	AgentTurnSettled TurnResultKind = iota
	AgentTurnAborted
	AgentTurnQueued
	AgentTurnFailed
)

// RetryEvent describes an attempt transition surfaced to a session client.
type RetryEvent struct {
	Start         bool
	Attempt       uint32
	MaxAttempts   uint32
	DelayMS       uint64
	ErrorMessage  string
	Reason        string
	Aborted       bool
	Success       bool
	FinalError    string
	RestoredModel string
}

// RetryNotification produces the stable engine wire projection.
func RetryNotification(event RetryEvent) map[string]any {
	if event.Start {
		return map[string]any{"type": "auto_retry_start", "attempt": event.Attempt, "maxAttempts": event.MaxAttempts, "delayMs": event.DelayMS, "errorMessage": event.ErrorMessage, "reason": event.Reason}
	}
	return map[string]any{"type": "auto_retry_end", "aborted": event.Aborted, "success": event.Success, "attempt": event.Attempt, "finalError": event.FinalError, "restoredModel": event.RestoredModel}
}

// TurnPromptKind selects the single representation admitted to a turn.
type TurnPromptKind uint8

const (
	TurnPromptUser TurnPromptKind = iota
	TurnPromptInjected
)

// TurnPrompt is either a user message or one injected custom row.
type TurnPrompt struct {
	Kind     TurnPromptKind
	Text     string
	Images   []agent.ImageContent
	Batch    []PromptBatchRow
	Message  *core.CustomMessage
	Behavior core.StreamingBehavior
}

// TurnOnceKind distinguishes one agent run's terminal result.
type TurnOnceKind uint8

const (
	TurnOnceAborted TurnOnceKind = iota
	TurnOnceNone
	TurnOnceMessage
	TurnOnceQueued
)

// TurnOnce is the result of one model-turn attempt.
type TurnOnce struct {
	Kind      TurnOnceKind
	Assistant *agent.AssistantMessage
}

// QueuedDeliveryConsumed marks a busy delivery accepted by the active turn.
type QueuedDeliveryConsumed struct{}

func (QueuedDeliveryConsumed) Error() string { return "delivery consumed by the running turn" }

// DropTrailingAssistant removes the failed assistant message before retrying the same prompt.
func DropTrailingAssistant(loop *agent.Agent) {
	messages := loop.State().Messages
	if len(messages) == 0 || messages[len(messages)-1].Assistant == nil {
		return
	}
	loop.SetMessages(messages[:len(messages)-1])
}

// AbortedAssistantMessage synthesizes the aborted turn result used by retry classification.
func AbortedAssistantMessage(model agent.Model) agent.AssistantMessage {
	return agent.AssistantMessage{
		Content: []agent.AssistantContent{{Type: "text", Text: &agent.TextContent{Text: ""}}},
		API:     model.API, Provider: model.Provider, Model: model.ID,
		Usage: agent.ZeroUsage(), StopReason: agent.StopReasonAborted,
		Timestamp: time.Now().UnixMilli(),
	}
}

// RetryEventToEngineEvent converts core retry events to the engine's wire envelope.
func RetryEventToEngineEvent(event core.AutoRetryEvent) (EngineEvent, error) {
	if event.Kind == "start" {
		reason := "quick"
		payload := map[string]any{
			"attempt": event.Attempt, "maxAttempts": event.MaxAttempts,
			"delayMs": event.DelayMS, "errorMessage": event.ErrorMessage, "reason": reason,
		}
		if event.Reason.BackupModel != "" {
			payload["reason"] = "backup"
			payload["backupModel"] = event.Reason.BackupModel
		}
		return EngineEventValue("auto_retry_start", payload)
	}
	payload := map[string]any{"aborted": event.Aborted, "success": event.Success, "attempt": event.Attempt}
	if event.FinalError != nil {
		payload["finalError"] = *event.FinalError
	}
	if event.RestoredModel != nil {
		payload["restoredModel"] = *event.RestoredModel
	}
	return EngineEventValue("auto_retry_end", payload)
}
