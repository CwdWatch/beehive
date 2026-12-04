package core

import agent "github.com/csmoke66/beehive/internal/agent"

// WithoutRefinements filters typed harness rows, not text that merely resembles a marker.
func WithoutRefinements(messages []agent.AgentMessage) []agent.AgentMessage {
	out := make([]agent.AgentMessage, 0, len(messages))
	for _, m := range messages {
		if m.RoleName() == "custom" {
			switch customType(m) {
			case "harness_digest", "refinement_notice", "refinement_outcome":
				continue
			}
		}
		out = append(out, m)
	}
	return out
}
