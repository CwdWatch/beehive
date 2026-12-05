package daemon

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// RetryDelay waits for the provider backoff unless the caller cancels first.
func RetryDelay(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// TurnAttemptResult captures settled assistant output or cancellation/failure.
type TurnAttemptResult struct {
	Message any
	Err     error
	Aborted bool
}

// ClassifyTurnAttempt selects the queue-facing result classification.
func ClassifyTurnAttempt(result TurnAttemptResult) TurnResult {
	if result.Aborted {
		return TurnResult{Kind: AgentTurnAborted}
	}
	if result.Err != nil {
		return TurnResult{Kind: AgentTurnFailed, Err: result.Err.Error(), Assistant: result.Message}
	}
	if result.Message == nil {
		return TurnResult{Kind: AgentTurnAborted}
	}
	var assistant *agent.AssistantMessage
	switch message := result.Message.(type) {
	case agent.AssistantMessage:
		assistant = &message
	case *agent.AssistantMessage:
		assistant = message
	}
	if assistant == nil {
		return TurnResult{Kind: AgentTurnSettled, Assistant: result.Message}
	}
	switch assistant.StopReason {
	case agent.StopReasonAborted:
		return TurnResult{Kind: AgentTurnAborted}
	case agent.StopReasonError:
		errorMessage := "Assistant response failed"
		if assistant.ErrorMessage != nil && *assistant.ErrorMessage != "" {
			errorMessage = *assistant.ErrorMessage
		}
		return TurnResult{Kind: AgentTurnFailed, Err: errorMessage, Assistant: result.Message}
	default:
		return TurnResult{Kind: AgentTurnSettled, Assistant: result.Message}
	}
}

// MissingCredentialMessage reports a provider login hint before a turn starts.
func (e *AgentSessionEngine) MissingCredentialMessage(model types.Model) *string {
	selection := e.modelSelection.Current()
	if e.config.FauxScript != nil || selection.APIKey != nil {
		return nil
	}
	resolution := e.ResolveRequestAuth(model)
	if resolution.Error != nil || resolution.APIKey != nil && *resolution.APIKey != "" {
		return nil
	}
	e.modelRegistryMu.RLock()
	registry := e.modelRegistry
	e.modelRegistryMu.RUnlock()
	if registry != nil && registry.HasConfiguredAuth(&model) {
		return nil
	}
	credential, hasCredential := e.requestAuthStore().GetAll().Credential(model.Provider)
	var message string
	if hasCredential && credential.Type == "oauth" {
		message = fmt.Sprintf("Authentication failed for %q. Credentials may have expired or network is unavailable.\n\nRun /login to update credentials.", model.Provider)
	} else {
		docs := core.DocsPath()
		message = fmt.Sprintf("No API key found for %s.\n\nUse /login to log into a provider via OAuth or API key. See:\n  %s\n  %s", model.Provider, filepath.Join(docs, "providers.md"), filepath.Join(docs, "models.md"))
	}
	return &message
}
