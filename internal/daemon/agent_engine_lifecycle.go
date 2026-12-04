package daemon

import (
	"path/filepath"
	"strings"
	"sync"
)

const BareSkillInvocationInstruction = "The user invoked this skill with no task text - ask what they want before executing any protocol inside it."

// EngineLifecycle owns mutable process/session values whose reads happen during turns.
type EngineLifecycle struct {
	mu              sync.RWMutex
	cwd             string
	steeringMode    string
	followUpMode    string
	hasSteeringMode bool
	hasFollowUpMode bool
}

// NewEngineLifecycle constructs the live lifecycle state from an initial cwd.
func NewEngineLifecycle(cwd string) *EngineLifecycle {
	return &EngineLifecycle{cwd: filepath.Clean(cwd)}
}

// CWD returns a consistent snapshot of the current session working directory.
func (l *EngineLifecycle) CWD() string { l.mu.RLock(); defer l.mu.RUnlock(); return l.cwd }

// SetCWD rebinds the session directory; consumers resolve it at use time.
func (l *EngineLifecycle) SetCWD(cwd string) { l.mu.Lock(); l.cwd = filepath.Clean(cwd); l.mu.Unlock() }

// SetQueueModes applies live queue delivery modes; an empty value preserves the default.
func (l *EngineLifecycle) SetQueueModes(steering, followUp *string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if steering != nil {
		l.steeringMode, l.hasSteeringMode = *steering, true
	}
	if followUp != nil {
		l.followUpMode, l.hasFollowUpMode = *followUp, true
	}
}

// QueueModes returns current configured modes and their presence bits.
func (l *EngineLifecycle) QueueModes() (steering string, hasSteering bool, followUp string, hasFollowUp bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.steeringMode, l.hasSteeringMode, l.followUpMode, l.hasFollowUpMode
}

// ExpandBareSkillInvocation adds the safety prompt only to a bare skill command.
func ExpandBareSkillInvocation(input string, expanded string) string {
	trimmed := strings.TrimSpace(input)
	if !strings.HasPrefix(trimmed, "/skill:") {
		return expanded
	}
	args := strings.TrimSpace(strings.TrimPrefix(trimmed, strings.Fields(trimmed)[0]))
	if args != "" || !strings.Contains(expanded, "<skill>") {
		return expanded
	}
	return expanded + "\n\n" + BareSkillInvocationInstruction
}
