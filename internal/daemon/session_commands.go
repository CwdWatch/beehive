package daemon

import (
	"encoding/json"
	"strings"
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
