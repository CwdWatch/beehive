package daemon

// ChildCloseReason determines how child shutdown is recorded.
type ChildCloseReason string

const (
	ChildCloseKilled   ChildCloseReason = "killed"
	ChildCloseShutdown ChildCloseReason = "shutdown"
	ChildCloseReplaced ChildCloseReason = "replaced"
)

func (r ChildCloseReason) WireMarker() (string, bool) {
	switch r {
	case ChildCloseShutdown:
		return "shutdown", true
	case ChildCloseReplaced:
		return "replaced", true
	default:
		return "", false
	}
}

// ParentIdentity carries the inheritance inputs needed when creating an RLM child.
type ParentIdentity struct {
	RLMDepth    uint32
	RLMMaxDepth uint32
	Model       *string
	CWD         *string
	SessionID   *string
	SessionFile *string
	Thinking    *string
	ChildScript *string
}

const DefaultRLMMaxDepth uint32 = 3

func ParentIdentityWithDefaultDepth() ParentIdentity {
	return ParentIdentity{RLMMaxDepth: DefaultRLMMaxDepth}
}

// RLMChildIdentity is the family-addressing snapshot for one child.
type RLMChildIdentity struct {
	RLMChildID      string
	ActiveSessionID string
	SessionID       *string
	SessionName     string
}

// DurableChildSelector prefers the persistent session id to the transient child id.
func DurableChildSelector(sessionID *string, childID string) string {
	if sessionID != nil && *sessionID != "" {
		return *sessionID
	}
	return childID
}
