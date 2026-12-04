package ai

import "strings"

const (
	APIAnthropicMessages         = "anthropic-messages"
	anthropicVersion             = "2023-06-01"
	oauthBeta                    = "oauth-2025-04-20"
	claudeCodeVersion            = "2.1.332"
	fineGrainedToolStreamingBeta = "fine-grained-tool-streaming-2025-05-14"
	interleavedThinkingBeta      = "interleaved-thinking-2025-05-14"
	compactionBeta               = "compact-2026-09-04"
)

var claudeCodeTools = [...]string{"Read", "Write", "Edit", "Bash", "Grep", "Glob", "AskUserQuestion", "EnterPlanMode", "ExitPlanMode", "KillShell", "NotebookEdit", "Skill", "Task", "TaskOutput", "TodoWrite", "WebFetch", "WebSearch"}

func toClaudeCodeName(name string) string {
	for _, tool := range claudeCodeTools {
		if strings.EqualFold(tool, name) {
			return tool
		}
	}
	return name
}
func fromClaudeCodeName(name string, tools []Tool) string {
	for _, tool := range tools {
		if strings.EqualFold(tool.Name, name) {
			return tool.Name
		}
	}
	return name
}

type AnthropicEffort uint8

const (
	AnthropicEffortLow AnthropicEffort = iota
	AnthropicEffortMedium
	AnthropicEffortHigh
	AnthropicEffortXhigh
	AnthropicEffortMax
)

func (e AnthropicEffort) String() string {
	switch e {
	case AnthropicEffortLow:
		return "low"
	case AnthropicEffortMedium:
		return "medium"
	case AnthropicEffortHigh:
		return "high"
	case AnthropicEffortXhigh:
		return "xhigh"
	case AnthropicEffortMax:
		return "max"
	}
	return ""
}

type AnthropicThinkingDisplay uint8

const (
	AnthropicThinkingSummarized AnthropicThinkingDisplay = iota
	AnthropicThinkingOmitted
)

func (d AnthropicThinkingDisplay) String() string {
	if d == AnthropicThinkingSummarized {
		return "summarized"
	}
	return "omitted"
}

type AnthropicToolChoice struct {
	Kind string
	Name string
}
