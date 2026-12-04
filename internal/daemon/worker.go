package daemon

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
	"path/filepath"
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
		if errA == nil && errB == nil && filepath.Clean(a) == filepath.Clean(b) {
			return true
		}
	}
	return false
}

func isGoalContextItem(item QueuedItem) bool {
	var row struct {
		CustomType string `json:"customType"`
	}
	return json.Unmarshal(item.CustomMessage, &row) == nil && row.CustomType == core.GoalContextCustomType
}

func isInboxNoticeCustomType(message json.RawMessage) bool {
	var row struct {
		CustomType string `json:"customType"`
	}
	return json.Unmarshal(message, &row) == nil && row.CustomType == types.InboxNoticeCustomType
}

func isInboxNoticeItem(item QueuedItem) bool { return isInboxNoticeCustomType(item.CustomMessage) }

func inboxNoticeIntakeError() string {
	return "Invalid customMessage: the " + types.InboxNoticeCustomType + " custom type is reserved for daemon-authored agent-inbox notices"
}

func isInjectedPromptItem(item QueuedItem) bool {
	return item.Policy == TurnInjected && !item.QueueVisible && !isInboxNoticeItem(item) && !IsReservedChildStatusJSON(item.CustomMessage)
}
