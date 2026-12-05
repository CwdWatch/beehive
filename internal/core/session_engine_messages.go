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
	fields := map[string]any{"runId": runID, "kind": kind, "detail": detail}
	if node != nil {
		fields["node"] = *node
	}
	details, _ := json.Marshal(fields)
	return CustomMessage{CustomType: FACTORY_PROGRESS_NOTICE_CUSTOM_TYPE, Content: types.UserContent{Text: content}, Display: true, Details: details, Timestamp: timestamp, Rest: types.NewOrderedObject()}
}
