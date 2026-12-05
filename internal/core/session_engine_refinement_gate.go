package core

import (
	"context"
	"encoding/json"

	"github.com/csmoke66/beehive/internal/agent"
)

// RefinementEnabled reads the live refinement switch; absent settings enable it.
func RefinementEnabled(settings *SettingsManager) bool {
	return settings == nil || settings.Reopen().GetHarnessRefinements()
}

func (s *AgentSession) HarnessRefinementsEnabled() bool {
	return s == nil || RefinementEnabled(s.RefinementSettings)
}

// WithoutRefinements removes only typed harness rows and their typed summary fields.
func WithoutRefinements(messages []agent.AgentMessage) []agent.AgentMessage {
	out := make([]agent.AgentMessage, 0, len(messages))
	for _, message := range messages {
		if message.RoleName() == "custom" {
			switch customType(message) {
			case "harness_digest", "refinement_notice", "refinement_outcome":
				continue
			}
		}
		if message.RoleName() == "compactionSummary" {
			var fields map[string]json.RawMessage
			if json.Unmarshal(message.Content, &fields) == nil {
				fields["harnessDigest"] = json.RawMessage("null")
				fields["harnessStateFingerprint"] = json.RawMessage("null")
				if content, err := json.Marshal(fields); err == nil {
					message.Content = content
				}
			}
			if message.Payload != nil {
				payload := make(map[string]any, len(message.Payload))
				for key, value := range message.Payload {
					payload[key] = value
				}
				payload["harnessDigest"] = nil
				payload["harnessStateFingerprint"] = nil
				message.Payload = payload
			}
		}
		out = append(out, message)
	}
	return out
}

// RefinementConvertToLLM resolves the setting for every provider request.
func RefinementConvertToLLM(settings *SettingsManager) agent.ConvertToLlmFn {
	return func(ctx context.Context, messages []agent.AgentMessage) (agent.ProviderMessages, error) {
		enabled := true
		if settings != nil {
			result := make(chan bool, 1)
			go func() { result <- settings.Reopen().GetHarnessRefinements() }()
			select {
			case enabled = <-result:
			case <-ctx.Done():
				return agent.ProviderMessages{}, ctx.Err()
			}
		}
		if !enabled {
			messages = WithoutRefinements(messages)
		}
		return agent.DefaultConvertToLlm()(ctx, messages)
	}
}
