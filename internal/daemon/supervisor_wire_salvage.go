package daemon

import "encoding/json"

// SalvageID extracts a request id from a malformed command line when the
// available prefix is still valid JSON.
func SalvageID(line string) string {
	var value map[string]any
	if json.Unmarshal([]byte(line), &value) != nil {
		return ""
	}
	id, _ := value["id"].(string)
	return id
}

// SalvageCommandType extracts a command type from either an envelope or a bare command.
func SalvageCommandType(line string) string {
	var value map[string]any
	if json.Unmarshal([]byte(line), &value) != nil {
		return ""
	}
	if command, ok := value["command"].(map[string]any); ok {
		value = command
	}
	kind, _ := value["type"].(string)
	return kind
}
