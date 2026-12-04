package daemon

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

// senderParentEdgeIs checks durable and active parent identities for a sender.
func senderParentEdgeIs(sender json.RawMessage, ownSessionID *string, ownActiveSessionID string, ownSessionFile string) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(sender, &fields) != nil {
		return false
	}
	read := func(key string) string {
		var value string
		_ = json.Unmarshal(fields[key], &value)
		return value
	}
	if parent := read("parentSessionId"); parent != "" && ownSessionID != nil && *ownSessionID == parent {
		return true
	}
	if parent := read("parentActiveSessionId"); parent != "" && parent == ownActiveSessionID {
		return true
	}
	if parent := read("parentSessionPath"); parent != "" && ownSessionFile != "" {
		a, errA := filepath.Abs(parent)
		b, errB := filepath.Abs(ownSessionFile)
		if errA == nil && errB == nil && strings.Clean(a) == strings.Clean(b) {
			return true
		}
	}
	return false
}
