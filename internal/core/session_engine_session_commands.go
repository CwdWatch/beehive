package core

// SessionCommandParams carries a parsed command and the interaction context required to execute it.
type SessionCommandParams struct {
	Name     string
	Args     string
	Text     string
	Headless bool
}
type SessionCommandExecution struct {
	Command  SessionSlashCommand
	Result   string
	Success  bool
	Severity string
	Error    *string
}
type CompactionExecution struct {
	Summary          string
	TokensBefore     uint64
	FirstKeptEntryID string
}

func SessionCommandEcho(command SessionSlashCommand) map[string]any {
	return map[string]any{"customType": "session_slash_command", "content": command.Text, "display": true, "details": map[string]any{"command": map[string]any{"name": command.Name, "args": command.Args, "text": command.Text}}}
}
func SessionCommandFailure(command SessionSlashCommand, err string) SessionCommandExecution {
	return SessionCommandExecution{Command: command, Result: "Command failed: " + err, Success: false, Severity: "error", Error: &err}
}
