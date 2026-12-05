package daemon

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/csmoke66/beehive/internal/core"
	"regexp"
	"strings"
)

// FamilyIdentity contains the durable aliases and explicit parent edges used by agent_message.
type FamilyIdentity struct {
	ActiveSessionID       string
	SessionID             string
	SessionFile           string
	ParentActiveSessionID string
	ParentSessionID       string
	ParentSessionPath     string
	RLMDepth              uint64
}

func nonemptyString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}
func rowDepth(row map[string]any) uint64 {
	switch depth := row["rlmDepth"].(type) {
	case uint64:
		return depth
	case uint32:
		return uint64(depth)
	case int:
		return uint64(max(depth, 0))
	case float64:
		if depth >= 0 {
			return uint64(depth)
		}
	case json.Number:
		n, _ := depth.Int64()
		if n >= 0 {
			return uint64(n)
		}
	}
	return 0
}

// FamilyIdentityFromSummary uses activeSessionID from config and the pushed summary's durable edges.
func FamilyIdentityFromSummary(summary map[string]any, activeSessionID string) FamilyIdentity {
	identity := FamilyIdentity{ActiveSessionID: activeSessionID}
	if summary == nil {
		return identity
	}
	identity.SessionID = nonemptyString(summary["sessionId"])
	identity.SessionFile = nonemptyString(summary["sessionFile"])
	identity.ParentActiveSessionID = nonemptyString(summary["parentActiveSessionId"])
	identity.ParentSessionID = nonemptyString(summary["parentSessionId"])
	if rowDepth(summary) > 0 {
		identity.ParentSessionPath = nonemptyString(summary["parentSessionPath"])
	}
	identity.RLMDepth = rowDepth(summary)
	return identity
}
func sessionFileID(path string) string {
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if !regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`).MatchString(stem) {
		return ""
	}
	return strings.ToLower(stem)
}

// SameSessionFile compares canonical session paths, then valid UUID session-file stems.
func SameSessionFile(left, right string) bool {
	if CanonicalSessionPath(left) == CanonicalSessionPath(right) {
		return true
	}
	a, b := sessionFileID(left), sessionFileID(right)
	return a != "" && a == b
}
func isTopLevel(identity FamilyIdentity) bool {
	return identity.ParentActiveSessionID == "" && identity.ParentSessionID == "" && identity.ParentSessionPath == ""
}
func (identity FamilyIdentity) relationshipToRow(row map[string]any) string {
	str := func(key string) string { return nonemptyString(row[key]) }
	depth := rowDepth(row)
	parentPath := ""
	if depth > 0 {
		parentPath = str("parentSessionPath")
	}
	parentActive := identity.ParentActiveSessionID
	parentID := identity.ParentSessionID
	parentFile := identity.ParentSessionPath
	// Parent match prefers persisted session ID, then active ID, then file alias.
	if parentID != "" && str("sessionId") == parentID {
		return "parent"
	}
	if parentActive != "" {
		active := str("activeSessionId")
		if active == "" {
			active = str("id")
		}
		if active == parentActive {
			return "parent"
		}
	}
	rowFile := str("sessionFile")
	if rowFile == "" {
		rowFile = str("sessionPath")
	}
	if parentFile != "" && rowFile != "" && SameSessionFile(rowFile, parentFile) {
		return "parent"
	}
	if identity.SessionID != "" && str("parentSessionId") == identity.SessionID {
		return "child"
	}
	if identity.ActiveSessionID != "" && str("parentActiveSessionId") == identity.ActiveSessionID {
		return "child"
	}
	if identity.SessionFile != "" && parentPath != "" && depth == identity.RLMDepth+1 && SameSessionFile(parentPath, identity.SessionFile) {
		return "child"
	}
	if isTopLevel(identity) {
		runtime := str("runtimeKind")
		if runtime != "subagent" && str("parentSessionId") == "" && str("parentActiveSessionId") == "" && parentPath == "" {
			return "sibling"
		}
		return ""
	}
	if identity.ParentSessionID != "" && str("parentSessionId") == identity.ParentSessionID {
		return "sibling"
	}
	if identity.ParentActiveSessionID != "" && str("parentActiveSessionId") == identity.ParentActiveSessionID {
		return "sibling"
	}
	if identity.ParentSessionPath != "" && parentPath != "" && depth == identity.RLMDepth && SameSessionFile(parentPath, identity.ParentSessionPath) {
		return "sibling"
	}
	return ""
}

// RelationshipTo applies the same durable edge precedence to a normalized family identity.
func (identity FamilyIdentity) RelationshipTo(row FamilyIdentity) string {
	return identity.relationshipToRow(map[string]any{"activeSessionId": row.ActiveSessionID, "sessionId": row.SessionID, "sessionFile": row.SessionFile, "parentActiveSessionId": row.ParentActiveSessionID, "parentSessionId": row.ParentSessionID, "parentSessionPath": row.ParentSessionPath, "rlmDepth": row.RLMDepth})
}

// LinkAgentMessageController implements the core agent-message interface for a worker.
type LinkAgentMessageController struct {
	Link              *SupervisorLink
	ActiveSessionID   string
	WorkerToken       string
	OwnSummary        *sync.Mutex
	Summary           *map[string]any
	Children          *SupervisorChildSessions
	PeerDialer        func(PeerTransportTicket) (PeerDeliveryTransport, error)
	ObserveChildUsage func(string)
}

// NewLinkAgentMessageController binds the worker's identity, roster cache, and child registry.
