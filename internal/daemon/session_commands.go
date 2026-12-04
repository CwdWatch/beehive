package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// SessionSlashCommand is a parsed daemon-side command that never enters model completion.
type SessionSlashCommand struct{ Name, Args, Text string }

// ParsePromptSessionCommand parses the session commands handled before turn admission.
func ParsePromptSessionCommand(text string) *SessionSlashCommand {
	nameEnd := strings.IndexFunc(text, func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' })
	name, rest := text, ""
	if nameEnd >= 0 {
		name, rest = text[:nameEnd], text[nameEnd:]
	}
	if name == "/autonomous" {
		return &SessionSlashCommand{Name: "autonomous", Args: strings.TrimSpace(rest), Text: text}
	}
	switch strings.TrimPrefix(name, "/") {
	case "compact", "refine", "goal":
		return &SessionSlashCommand{Name: strings.TrimPrefix(name, "/"), Args: strings.TrimSpace(rest), Text: text}
	default:
		return nil
	}
}

// CustomMessageValue returns the role-wrapped custom message row used on the worker wire.
func CustomMessageValue(message map[string]any) json.RawMessage {
	message["role"] = "custom"
	b, err := json.Marshal(message)
	if err != nil {
		return json.RawMessage("null")
	}
	return b
}

const (
	sessionSlashCommandType       = "session_slash_command"
	sessionSlashCommandResultType = "session_slash_command_result"
)

// SessionCommandExecution captures durable command rows and optional compaction effects.
type SessionCommandExecution struct {
	Messages          []map[string]any
	CompactionEntry   any
	CompactionResult  any
	IpythonState      map[string]any
	CompactionSkipped string
	Error             string
	PendingRefinement any
}

// SessionCommandRunner executes an engine command and applies command-specific state changes.
type SessionCommandRunner interface {
	ExecuteSessionCommand(context.Context, *SessionSlashCommand) (SessionCommandExecution, error)
	ReportBackgroundRefinement(any)
	ClearAutonomousContinuations()
}

// SessionCommandEvent is emitted in-order to the worker's session event stream.
type SessionCommandEvent map[string]any

func commandDetails(command *SessionSlashCommand) map[string]any {
	return map[string]any{"command": map[string]any{"name": command.Name, "args": command.Args, "text": command.Text}}
}
func sessionCommandRow(command *SessionSlashCommand, kind, content string, success bool, severity string, errorText string) map[string]any {
	details := commandDetails(command)
	if kind == sessionSlashCommandResultType {
		details["success"] = success
		details["severity"] = severity
		if errorText != "" {
			details["error"] = errorText
		}
	}
	return map[string]any{"customType": kind, "content": content, "display": true, "details": details, "timestamp": uint64(time.Now().UnixMilli())}
}

// RunSessionCommand emits the attempted command first, executes it, and keeps compaction
// start, kernel notice, settled compaction end, and result rows in wire order.
func RunSessionCommand(ctx context.Context, runner SessionCommandRunner, command *SessionSlashCommand, emit func(SessionCommandEvent) bool) (*SessionCommandExecution, bool) {
	isCompact := command.Name == "compact"
	if !emit(SessionCommandEvent{"type": "custom_message", "message": CustomMessageValue(sessionCommandRow(command, sessionSlashCommandType, command.Text, false, "", ""))}) {
		return nil, false
	}
	if isCompact && !emit(SessionCommandEvent{"type": "compaction_start", "mode": "manual", "customInstructions": nonemptyTrimmed(command.Args)}) {
		return nil, false
	}
	execution, err := runner.ExecuteSessionCommand(ctx, command)
	if err != nil {
		execution = SessionCommandExecution{Messages: []map[string]any{sessionCommandRow(command, sessionSlashCommandType, command.Text, false, "", ""), sessionCommandRow(command, sessionSlashCommandResultType, "Command failed: "+err.Error(), false, "error", err.Error())}, Error: err.Error()}
		if isCompact && !emit(SessionCommandEvent{"type": "compaction_end", "success": false, "severity": "error", "message": "Compaction failed: " + err.Error()}) {
			return nil, false
		}
		if !emit(SessionCommandEvent{"type": "custom_message", "message": CustomMessageValue(execution.Messages[1])}) {
			return nil, false
		}
		return &execution, true
	}
	if execution.PendingRefinement != nil {
		runner.ReportBackgroundRefinement(execution.PendingRefinement)
	}
	if execution.IpythonState != nil && !emit(SessionCommandEvent{"type": "custom_message", "message": CustomMessageValue(execution.IpythonState)}) {
		return nil, false
	}
	if isCompact {
		end := SessionCommandEvent{"type": "compaction_end", "entry": execution.CompactionEntry, "result": execution.CompactionResult, "success": execution.CompactionEntry != nil}
		if execution.CompactionSkipped != "" {
			end["success"] = false
			end["message"] = execution.CompactionSkipped
			end["severity"] = "warning"
		}
		if execution.Error != "" {
			end["success"] = false
			end["message"] = "Compaction failed: " + execution.Error
			end["severity"] = "error"
		}
		if !emit(end) {
			return nil, false
		}
	}
	if command.Name == "autonomous" {
		runner.ClearAutonomousContinuations()
	}
	for i := 1; i < len(execution.Messages); i++ {
		if !emit(SessionCommandEvent{"type": "custom_message", "message": CustomMessageValue(execution.Messages[i])}) {
			return nil, false
		}
	}
	return &execution, true
}
func nonemptyTrimmed(text string) any {
	if v := strings.TrimSpace(text); v != "" {
		return v
	}
	return nil
}

// SessionCommandFailureRow encodes a durable failed-attempt result.
func SessionCommandFailureRow(command *SessionSlashCommand, err error) map[string]any {
	if err == nil {
		err = fmt.Errorf("unknown session command failure")
	}
	return sessionCommandRow(command, sessionSlashCommandResultType, "Command failed: "+err.Error(), false, "error", err.Error())
}
