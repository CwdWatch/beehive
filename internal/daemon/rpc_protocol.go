package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
)

type RPCResponseData struct {
	Present bool
	Value   any
}
type RPCCommand struct {
	ID      any
	HasID   bool
	Command string
	Payload map[string]any
}
type RPCParsedLine struct {
	Command    *RPCCommand
	ParseError map[string]any
}

func RPCSuccess(id any, hasID bool, command string, data RPCResponseData) map[string]any {
	out := map[string]any{"type": "response", "command": command, "success": true}
	if hasID {
		out["id"] = id
	}
	if data.Present {
		out["data"] = data.Value
	}
	return out
}
func RPCError(id any, hasID bool, command, message string) map[string]any {
	out := map[string]any{"type": "response", "command": command, "success": false, "error": message}
	if hasID {
		out["id"] = id
	}
	return out
}
func RPCParseLine(line string) RPCParsedLine {
	var payload map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &payload); err != nil {
		return RPCParsedLine{ParseError: RPCError(nil, false, "parse", fmt.Sprintf("Failed to parse command: %v", err))}
	}
	cmd, ok := payload["type"].(string)
	if !ok {
		return RPCParsedLine{ParseError: RPCError(nil, false, "parse", "Invalid command: expected an object with a string type")}
	}
	id, has := payload["id"]
	if id == nil {
		has = false
	}
	return RPCParsedLine{Command: &RPCCommand{ID: id, HasID: has, Command: cmd, Payload: payload}}
}
