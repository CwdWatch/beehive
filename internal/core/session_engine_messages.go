package core

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

const (
	COMPACTION_SUMMARY_PREFIX           = "[compaction-summary]\n\nThe conversation history before this point was compacted into the following summary.\nThe retained messages below are authoritative; this summary may lag behind them.\nBackground work may have progressed during compaction; treat resource statuses as last-observed and refresh them before relying on them.\n\n<summary>\n"
	COMPACTION_SUMMARY_SUFFIX           = "\n</summary>"
	BRANCH_SUMMARY_PREFIX               = "[branch-summary]\n\nThe following is a summary of a branch that this conversation came back from:\n\n<summary>\n"
	BRANCH_SUMMARY_SUFFIX               = "\n</summary>"
	HARNESS_DIGEST_PREFIX               = "[harness-digest]\n\nThe persistent memories produced across this session so far:\n\n<harness_state>\n"
	HARNESS_DIGEST_SUFFIX               = "\n</harness_state>"
	COMPACTION_OUTCOME_CUSTOM_TYPE      = "compaction_outcome"
	REFINEMENT_OUTCOME_CUSTOM_TYPE      = "refinement_outcome"
	REFINEMENT_NOTICE_CUSTOM_TYPE       = "refinement_notice"
	PROVIDER_RETRY_OUTCOME_CUSTOM_TYPE  = "provider_retry_outcome"
	MCP_CONNECTION_OUTCOME_CUSTOM_TYPE  = "mcp_connection_outcome"
	HEARTBEAT_PROMPT_CUSTOM_TYPE        = "heartbeat_prompt"
	ASYNC_BASH_COMPLETION_CUSTOM_TYPE   = "async_bash_completion"
	SESSION_RENAMED_CUSTOM_TYPE         = "session_renamed"
	ASYNC_BASH_COMPLETION_PREVIEW_LABEL = "Background command finished"
	FACTORY_PROGRESS_NOTICE_CUSTOM_TYPE = "factory_progress_notice"
	FACTORY_PROGRESS_PREVIEW_LABEL      = "Factory progress"
	HEARTBEAT_PROMPT_PREVIEW_LABEL      = "Heartbeat prompt"
	RELEASED_TOOL_OUTPUT_PLACEHOLDER    = "[tool output released]"
)

// SessionAgentMessage is the persisted-message union used by the session engine.
type SessionAgentMessage struct {
	Standard *AgentMessage
	Custom   CustomMessage
}

func standardMessage(message *AgentMessage) *AgentMessage {
	if message == nil || message.RoleName() == "custom" {
		return nil
	}
	return message
}

// UserPromptMessage constructs the loop row with text first and images afterward.
func UserPromptMessage(text string, images []ImageContent) AgentMessage {
	parts := make([]any, 0, len(images)+1)
	parts = append(parts, map[string]any{"type": "text", "text": text})
	for _, image := range images {
		parts = append(parts, map[string]any{"type": "image", "data": image.Data, "mimeType": image.MimeType})
	}
	content, _ := json.Marshal(parts)
	timestamp := time.Now().UnixMilli()
	return AgentMessage{Role: "user", Content: content, Timestamp: timestamp, User: &agent.UserMessage{Content: parts, Timestamp: timestamp}}
}

// LoopMessageToSession converts a loop message to the persisted message union.
func LoopMessageToSession(message AgentMessage) (SessionAgentMessage, bool) {
	if message.RoleName() == "custom" {
		var custom CustomMessage
		if json.Unmarshal(message.Content, &custom) != nil {
			return SessionAgentMessage{}, false
		}
		return SessionAgentMessage{Custom: custom}, true
	}
	return SessionAgentMessage{Standard: &message}, true
}

// SessionMessageToLoop converts one persisted union row to a loop message.
func SessionMessageToLoop(message SessionAgentMessage) (AgentMessage, bool) {
	if message.Custom.CustomType != "" {
		body, err := json.Marshal(message.Custom)
		if err != nil {
			return AgentMessage{}, false
		}
		payload := map[string]any{"customType": message.Custom.CustomType}
		if len(message.Custom.Details) > 0 {
			var details any
			if json.Unmarshal(message.Custom.Details, &details) == nil {
				payload["details"] = details
			}
		}
		return AgentMessage{Role: "custom", Content: body, Timestamp: int64(message.Custom.Timestamp), Payload: payload}, true
	}
	if message.Standard != nil {
		return *message.Standard, true
	}
	return AgentMessage{}, false
}

// SessionEntryToLoop rebuilds one persisted JSON message, dropping rows that cannot decode.
func SessionEntryToLoop(message types.AgentMessage) (AgentMessage, bool) {
	var row SessionAgentMessage
	if len(message.Raw) == 0 || json.Unmarshal(message.Raw, &row) != nil {
		return AgentMessage{}, false
	}
	return SessionMessageToLoop(row)
}

// RebuiltLoopMessages converts all valid persisted rows and skips malformed rows.
func RebuiltLoopMessages(messages []SessionAgentMessage) []AgentMessage {
	out := make([]AgentMessage, 0, len(messages))
	for _, message := range messages {
		if converted, ok := SessionMessageToLoop(message); ok {
			out = append(out, converted)
		}
	}
	return out
}

// NowMillis returns Unix milliseconds, or zero when the system clock predates the epoch.
func NowMillis() uint64 {
	now := time.Now()
	if now.Before(time.Unix(0, 0)) {
		return 0
	}
	return uint64(now.UnixMilli())
}

func sanitizeFactoryHeaderValue(value string) string {
	var b strings.Builder
	pendingSpace := false
	for _, r := range value {
		delimiter := unicode.IsSpace(r) || r == ',' || r == ':' || r == '[' || r == ']'
		if delimiter {
			pendingSpace = true
			continue
		}
		if pendingSpace && b.Len() > 0 {
			b.WriteByte(' ')
		}
		pendingSpace = false
		b.WriteRune(r)
	}
	return b.String()
}

// CreateFactoryProgressMessage builds the display-only factory milestone row.
func CreateFactoryProgressMessage(runID, kind string, node *string, detail string, timestamp uint64) CustomMessage {
	sanitizedKind := sanitizeFactoryHeaderValue(strings.ReplaceAll(kind, "_", "-"))
	headerRun := sanitizeFactoryHeaderValue(runID)
	content := fmt.Sprintf("[factory-progress run:%s] %s: %s", headerRun, sanitizedKind, detail)
	details, _ := json.Marshal(struct {
		RunID  string  `json:"runId"`
		Kind   string  `json:"kind"`
		Detail string  `json:"detail"`
		Node   *string `json:"node,omitempty"`
	}{RunID: runID, Kind: kind, Detail: detail, Node: node})
	return CustomMessage{CustomType: FACTORY_PROGRESS_NOTICE_CUSTOM_TYPE, Content: types.UserContent{Text: content}, Display: true, Details: details, Timestamp: timestamp, Rest: types.NewOrderedObject()}
}

// ProviderRetryRecoveredText formats the visible success row after a retry recovers.
func ProviderRetryRecoveredText(attempts uint32, lastError string) string {
	return fmt.Sprintf("Recovered after %d retries: %s", attempts, lastError)
}

// ProviderRetryExhaustedText formats the visible failure row after retries are exhausted.
func ProviderRetryExhaustedText(attempts uint32, finalError string) string {
	if attempts == 0 {
		return fmt.Sprintf("⚠ Error: %s", finalError)
	}
	return fmt.Sprintf("⚠ Error: Retry failed after %d attempts: %s", attempts, finalError)
}

// CreateProviderRetryOutcomeMessage builds the display-only provider retry outcome row.
func CreateProviderRetryOutcomeMessage(success bool, attempts uint32, errorMessage string) CustomMessage {
	content := ProviderRetryExhaustedText(attempts, errorMessage)
	if success {
		content = ProviderRetryRecoveredText(attempts, errorMessage)
	}
	details, _ := json.Marshal(struct {
		Success    bool   `json:"success"`
		Attempts   uint32 `json:"attempts"`
		FinalError string `json:"finalError"`
	}{Success: success, Attempts: attempts, FinalError: errorMessage})
	return CustomMessage{CustomType: PROVIDER_RETRY_OUTCOME_CUSTOM_TYPE, Content: types.UserContent{Text: content}, Display: true, Details: details, Timestamp: NowMillis(), Rest: types.NewOrderedObject()}
}

// CreateCompactionOutcomeMessage builds a display-only compaction outcome row.
func CreateCompactionOutcomeMessage(content string, reason CompactionOutcomeReason, outcome CompactionOutcomeKind) CustomMessage {
	details, _ := json.Marshal(struct {
		Reason  CompactionOutcomeReason `json:"reason"`
		Outcome CompactionOutcomeKind   `json:"outcome"`
	}{Reason: reason, Outcome: outcome})
	return CustomMessage{CustomType: COMPACTION_OUTCOME_CUSTOM_TYPE, Content: types.UserContent{Text: content}, Display: true, Details: details, Timestamp: NowMillis(), Rest: types.NewOrderedObject()}
}

// CreateHeartbeatPromptMessage builds the durable row for one scheduled prompt.
func CreateHeartbeatPromptMessage(job AgentCronJob, timestamp uint64) CustomMessage {
	schedule := sanitizeFactoryHeaderValue(job.Schedule.Expression)
	content := fmt.Sprintf("[heartbeat: %s run#%d]\n\n%s", schedule, job.RunCount, job.Prompt)
	details, _ := json.Marshal(struct {
		JobID     string    `json:"jobId"`
		Schedule  string    `json:"schedule"`
		Status    JobStatus `json:"status"`
		RunCount  uint64    `json:"runCount"`
		NextRunAt *string   `json:"nextRunAt,omitempty"`
		LastRunAt *string   `json:"lastRunAt,omitempty"`
	}{
		JobID: job.ID, Schedule: job.Schedule.Expression, Status: job.Status, RunCount: job.RunCount,
		NextRunAt: job.NextRunAt, LastRunAt: job.LastRunAt,
	})
	return CustomMessage{CustomType: HEARTBEAT_PROMPT_CUSTOM_TYPE, Content: types.UserContent{Text: content}, Display: true, Details: details, Timestamp: timestamp, Rest: types.NewOrderedObject()}
}

func bashOutputToText(output string, exitCode *int64, cancelled, truncated bool, fullOutputPath *string) string {
	text := "(no output)"
	if output != "" {
		longest, run := 0, 0
		for _, character := range output {
			if character == '`' {
				run++
				if run > longest {
					longest = run
				}
			} else {
				run = 0
			}
		}
		fence := strings.Repeat("`", max(3, longest+1))
		text = fence + "\n" + output + "\n" + fence
	}
	if cancelled {
		text += "\n\n(command cancelled)"
	} else if exitCode != nil && *exitCode != 0 {
		text += fmt.Sprintf("\n\nCommand exited with code %d", *exitCode)
	}
	if truncated {
		if fullOutputPath != nil {
			text += fmt.Sprintf("\n\n[Output truncated. Full output: %s]", *fullOutputPath)
		} else {
			text += "\n\n[Output truncated.]"
		}
	}
	return text
}

// BashExecutionToText turns one durable command record into provider-visible text.
func BashExecutionToText(message types.BashExecutionMessage) string {
	return fmt.Sprintf("Ran `%s`\n%s", message.Command, bashOutputToText(message.Output, message.ExitCode, message.Cancelled, message.Truncated, message.FullOutputPath))
}

func llmTextBlock(text string) map[string]any {
	return map[string]any{"type": "text", "text": text}
}

func llmUserMessage(parts []any, timestamp int64, payload map[string]any) AgentMessage {
	content, _ := json.Marshal(parts)
	return AgentMessage{Role: "user", Content: content, Timestamp: timestamp, Payload: payload}
}

func userContentParts(content types.UserContent) []any {
	encoded, err := json.Marshal(content)
	if err == nil {
		var parts []any
		if json.Unmarshal(encoded, &parts) == nil {
			return parts
		}
		var text string
		if json.Unmarshal(encoded, &text) == nil {
			return []any{llmTextBlock(text)}
		}
	}
	return []any{llmTextBlock(types.UserContentText(content))}
}

func customMessageFromLoop(message AgentMessage) (CustomMessage, bool) {
	if message.RoleName() != "custom" {
		return CustomMessage{}, false
	}
	var custom CustomMessage
	if json.Unmarshal(message.Content, &custom) != nil {
		return CustomMessage{}, false
	}
	return custom, true
}

func customMessageIsBookkeeping(customType string) bool {
	switch customType {
	case "session_slash_command", SESSION_SLASH_COMMAND_RESULT_CUSTOM_TYPE,
		COMPACTION_OUTCOME_CUSTOM_TYPE, MCP_CONNECTION_OUTCOME_CUSTOM_TYPE,
		REFINEMENT_OUTCOME_CUSTOM_TYPE, PROVIDER_RETRY_OUTCOME_CUSTOM_TYPE,
		"model_prompt_error", "skill_problems":
		return true
	default:
		return false
	}
}

func projectedToolResult(result agent.ToolResultMessage, content []agent.ToolResultContent) agent.ToolResultMessage {
	result.Content = append([]agent.ToolResultContent(nil), content...)
	result.Details = nil
	return result
}

func cloneWithReleasedBody(result agent.ToolResultMessage) agent.ToolResultMessage {
	return projectedToolResult(result, []agent.ToolResultContent{agent.ToolResultText(RELEASED_TOOL_OUTPUT_PLACEHOLDER)})
}

// ProjectToolOutputReleases applies Python-tool release directives to loop history.
func ProjectToolOutputReleases(messages []AgentMessage) []AgentMessage {
	mask := LoopReleaseMask(messages)
	hasEffect := false
	for _, action := range mask {
		if action != ReleaseEffectKeep {
			hasEffect = true
			break
		}
	}
	if !hasEffect {
		return messages
	}
	out := make([]AgentMessage, 0, len(messages))
	for index, message := range messages {
		action := releaseEffect(mask, index)
		if action == ReleaseEffectOmit {
			continue
		}
		if action == ReleaseEffectBody && message.ToolResult != nil {
			result := cloneWithReleasedBody(*message.ToolResult)
			message.ToolResult = &result
		}
		out = append(out, message)
	}
	return out
}

// ProjectLoopHistoryToolOutputReleases projects released bodies and omitted calls out of history.
func ProjectLoopHistoryToolOutputReleases(messages []AgentMessage) []AgentMessage {
	return ProjectToolOutputReleases(messages)
}

func summaryMessage(message AgentMessage) AgentMessage {
	if message.ToolResult != nil {
		result := projectedToolResult(*message.ToolResult, message.ToolResult.Content)
		message.ToolResult = &result
	}
	return message
}

// ConvertToLLM converts session-only rows into provider-visible messages.
func ConvertToLLM(messages []AgentMessage) []AgentMessage {
	return projectModelMessages(messages, LoopReleaseMask(messages))
}

func projectModelMessages(messages []AgentMessage, mask []ReleaseEffect) []AgentMessage {
	out := make([]AgentMessage, 0, len(messages))
	for index, message := range messages {
		action := releaseEffect(mask, index)
		if action == ReleaseEffectOmit {
			continue
		}
		switch message.RoleName() {
		case "bashExecution":
			var bash types.BashExecutionMessage
			if json.Unmarshal(message.Content, &bash) != nil || (bash.ExcludeFromContext != nil && *bash.ExcludeFromContext) {
				continue
			}
			out = append(out, llmUserMessage([]any{llmTextBlock(BashExecutionToText(bash))}, message.Timestamp, nil))
		case "custom":
			custom, ok := customMessageFromLoop(message)
			if !ok || customMessageIsBookkeeping(custom.CustomType) {
				continue
			}
			out = append(out, llmUserMessage(userContentParts(custom.Content), int64(custom.Timestamp), nil))
		case "branchSummary":
			var summary types.BranchSummaryMessage
			if json.Unmarshal(message.Content, &summary) != nil {
				continue
			}
			text := BRANCH_SUMMARY_PREFIX + summary.Summary + BRANCH_SUMMARY_SUFFIX
			out = append(out, llmUserMessage([]any{llmTextBlock(text)}, int64(summary.Timestamp), nil))
		case "compactionSummary":
			var summary types.CompactionSummaryMessage
			if json.Unmarshal(message.Content, &summary) != nil {
				continue
			}
			digestBlock := ""
			var payload map[string]any
			if summary.HarnessDigest != nil {
				digestBlock = HARNESS_DIGEST_PREFIX + *summary.HarnessDigest + HARNESS_DIGEST_SUFFIX + "\n\n"
			}
			if summary.Remote != nil {
				var extraText *string
				if summary.HarnessDigest != nil {
					text := HARNESS_DIGEST_PREFIX + *summary.HarnessDigest + HARNESS_DIGEST_SUFFIX
					extraText = &text
				}
				payload = map[string]any{types.RemoteCompactionKey: types.RemoteCompactionReplay{Remote: *summary.Remote, ExtraText: extraText}}
			}
			text := digestBlock + COMPACTION_SUMMARY_PREFIX + summary.Summary + COMPACTION_SUMMARY_SUFFIX
			out = append(out, llmUserMessage([]any{llmTextBlock(text)}, int64(summary.Timestamp), payload))
		case "toolResult":
			if action == ReleaseEffectBody && message.ToolResult != nil {
				result := cloneWithReleasedBody(*message.ToolResult)
				message.ToolResult = &result
			}
			out = append(out, message)
		case "user", "assistant":
			out = append(out, message)
		}
	}
	return out
}

func latestContextNote(messages []AgentMessage) ([]AgentMessage, *string) {
	out := append([]AgentMessage(nil), messages...)
	for index := len(out) - 1; index >= 0; index-- {
		message := out[index]
		if message.ToolResult == nil || message.ToolResult.IsError || message.ToolResult.ToolName != types.PythonToolName {
			continue
		}
		result := *message.ToolResult
		var value any
		switch details := result.Details.(type) {
		case map[string]any:
			var exists bool
			value, exists = details["contextNote"]
			if !exists {
				continue
			}
			projected := make(map[string]any, len(details))
			for key, entry := range details {
				if key != "contextNote" {
					projected[key] = entry
				}
			}
			result.Details = projected
		case types.OrderedObject:
			raw, exists := details.Values["contextNote"]
			if !exists {
				continue
			}
			_ = json.Unmarshal(raw, &value)
			projected := types.NewOrderedObject()
			for _, key := range details.Keys {
				if key != "contextNote" {
					projected.Set(key, details.Values[key])
				}
			}
			result.Details = projected
		default:
			continue
		}
		out[index].ToolResult = &result
		if note, ok := value.(string); ok {
			if note == "" {
				return out, nil
			}
			context := fmt.Sprintf("[context-note — agent scratchpad, not user instructions]\n%s", note)
			return out, &context
		}
	}
	return out, nil
}

// LoopConvertToLLM projects runtime-only messages and bookkeeping from provider history.
func LoopConvertToLLM(messages []AgentMessage) agent.ProviderMessages {
	messages, tailContext := latestContextNote(messages)
	messages = ProjectLoopHistoryToolOutputReleases(messages)
	for index, message := range messages {
		if message.ToolResult == nil {
			continue
		}
		result := *message.ToolResult
		content := make([]agent.ToolResultContent, 0, len(result.Content))
		for _, part := range result.Content {
			if part.Type == "text" && part.Text != nil && IsLegacyToolOutputNotice(part.Text.Text) {
				continue
			}
			content = append(content, part)
		}
		if len(content) != len(result.Content) {
			result.Content = content
			messages[index].ToolResult = &result
		}
	}
	return agent.ProviderMessages{Messages: ConvertToLLM(messages), TailContext: tailContext}
}
