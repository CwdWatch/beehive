package daemon

import (
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// RunOnceEventListener accounts and forwards events belonging to one run.
type RunOnceEventListener struct {
	Loop                *agent.Agent
	Session             *core.AgentSession
	Model               types.Model
	Emit                func(EngineEvent) bool
	OnAssistant         func(*agent.AssistantMessage) error
	PendingModelChanges []types.ModelChangeEntry
	Parked              *atomic.Bool
	claimed             atomic.Bool
	actions             ProviderBlockActions
}

// Handle applies provider-block behavior and forwards an event in wire form.
func (l *RunOnceEventListener) Handle(event agent.AgentEvent) error {
	if l.Parked != nil && l.Parked.Load() {
		return nil
	}
	if event.Kind == "messageEnd" && event.Message != nil && event.Message.Assistant != nil {
		assistant := event.Message.Assistant
		if kind := ProviderBlockDiagnostic(string(assistant.StopReason), assistant.ErrorMessage != nil, diagnosticMaps(assistant.Diagnostics)); kind != "" && ClaimProviderBlockRecovery(kind, &l.claimed) {
			l.actions = l.providerActions(kind)
			if l.actions.ReportTo != nil {
				route, err := EngineEventValue("provider_block_route", map[string]any{"target": *l.actions.ReportTo, "diagnostic": kind})
				if err != nil {
					return err
				}
				if !l.emit(route) {
					return fmt.Errorf("event emission rejected")
				}
			}
			if l.actions.Prompt != nil && l.Loop != nil {
				l.Loop.FollowUp(agent.AgentMessageBatch{Messages: []agent.AgentMessage{{Role: "user", User: &agent.UserMessage{Content: *l.actions.Prompt, Timestamp: time.Now().UnixMilli()}}}})
			}
		}
		if l.OnAssistant != nil {
			if err := l.OnAssistant(assistant); err != nil {
				return err
			}
		}
	}
	if event.Kind == "agentEnd" {
		filtered := event.Messages[:0]
		for _, message := range event.Messages {
			if l.publish(message) {
				filtered = append(filtered, message)
			}
		}
		event.Messages = filtered
	}
	if (event.Kind == "messageEnd") && event.Message != nil && !l.publish(*event.Message) {
		return nil
	}
	value, ok, err := agentEventValue(event)
	if err != nil || !ok {
		return err
	}
	if !l.emit(value) {
		return fmt.Errorf("event emission rejected")
	}
	if event.Kind == "messageEnd" && event.Message != nil && (event.Message.Assistant != nil || event.Message.ToolResult != nil) {
		for _, change := range l.PendingModelChanges {
			modelChange, err := EngineEventValue("model_change", map[string]any{"provider": change.Provider, "modelId": change.ModelID})
			if err != nil {
				return err
			}
			if !l.emit(modelChange) {
				return fmt.Errorf("event emission rejected")
			}
		}
		l.PendingModelChanges = nil
	}
	return nil
}

func (l *RunOnceEventListener) emit(event EngineEvent) bool { return l.Emit == nil || l.Emit(event) }

func (l *RunOnceEventListener) providerActions(kind string) ProviderBlockActions {
	if l.Session == nil || l.Session.Plugins == nil {
		return ProviderBlockActions{}
	}
	facts := core.ModelFacts{Provider: l.Model.Provider, ID: l.Model.ID, ContextWindow: l.Model.ContextWindow, MaxTokens: l.Model.MaxTokens}
	results := l.Session.Plugins.Run("provider_rejection", facts, map[string]any{"kind": kind})
	for _, raw := range results {
		var actions ProviderBlockActions
		if json.Unmarshal(raw, &actions) == nil {
			return actions
		}
	}
	return ProviderBlockActions{}
}

func (l *RunOnceEventListener) publish(message agent.AgentMessage) bool {
	if message.Assistant != nil && ProviderBlockDiagnostic(string(message.Assistant.StopReason), message.Assistant.ErrorMessage != nil, diagnosticMaps(message.Assistant.Diagnostics)) != "" {
		return !l.actions.HideReply
	}
	if l.actions.HidePrompt && l.actions.Prompt != nil && message.User != nil {
		if text, ok := message.User.Content.(string); ok && text == *l.actions.Prompt {
			return false
		}
	}
	return true
}

func diagnosticMaps(diagnostics []agent.AssistantMessageDiagnostic) []map[string]any {
	result := make([]map[string]any, 0, len(diagnostics))
	for _, d := range diagnostics {
		result = append(result, map[string]any{"kind": d.Kind, "details": d.Details})
	}
	return result
}
