package daemon

import "encoding/json"

// DaemonClosingShutdownEvent is the broadcast frame sent before supervisor shutdown.
func DaemonClosingShutdownEvent() json.RawMessage {
	return json.RawMessage(`{"type":"daemon_closing","reason":"shutdown"}`)
}
