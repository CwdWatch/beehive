package daemon

import "encoding/json"

// ClientLines is a sequence of client wire frames and a close-after-write flag.
type ClientLines struct {
	Frames []json.RawMessage
	Close  bool
}

// ClientCommandEnvelope carries the JSON command and identifiers echoed by its reply.
type ClientCommandEnvelope struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Command json.RawMessage `json:"command"`
}

// ClientCommandType resolves the command type from a bare command or envelope.
func ClientCommandType(command json.RawMessage) string {
	var v map[string]json.RawMessage
	if json.Unmarshal(command, &v) != nil {
		return ""
	}
	if nested, ok := v["command"]; ok {
		command = nested
		v = nil
		_ = json.Unmarshal(command, &v)
	}
	var kind string
	_ = json.Unmarshal(v["type"], &kind)
	return kind
}
