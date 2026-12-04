package daemon

import (
	"path/filepath"
	"strings"
	"sync"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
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
	name, args, ok := types.ParseSlashCommand(input)
	if !ok || !strings.HasPrefix(name, "skill:") || strings.TrimSpace(args) != "" || types.ParseSkillBlock(expanded) == nil {
		return expanded
	}
	return expanded + "\n\n" + BareSkillInvocationInstruction
}

// SetAutonomousDriver replaces continuation policy with an injected driver.
func (e *AgentSessionEngine) SetAutonomousDriver(driver core.AutonomousDriver) {
	e.autonomousDriverMu.Lock()
	e.autonomousDriver = driver
	e.autonomousDriverDefault.Store(false)
	e.autonomousDriverMu.Unlock()
}

// CWD returns the active session working directory.
func (e *AgentSessionEngine) CWD() string { return e.lifecycle.CWD() }

// SetCWD rebinds the live session and refreshes the product default autonomous driver.
func (e *AgentSessionEngine) SetCWD(cwd string) {
	e.lifecycle.SetCWD(cwd)
	if e.autonomousDriverDefault.Load() {
		e.autonomousDriverMu.Lock()
		if e.autonomousDriverDefault.Load() {
			e.autonomousDriver = core.NewShellAutonomousDriver(cwd)
		}
		e.autonomousDriverMu.Unlock()
	}
}

// AutonomousDriver returns the current continuation policy safely.
func (e *AgentSessionEngine) AutonomousDriver() core.AutonomousDriver {
	e.autonomousDriverMu.RLock()
	defer e.autonomousDriverMu.RUnlock()
	return e.autonomousDriver
}

// SetLiveQueueModes updates delivery mode at both lifecycle and runner layers.
func (e *AgentSessionEngine) SetLiveQueueModes(steering, followUp *string) {
	e.lifecycle.SetQueueModes(steering, followUp)
	s, f := "", ""
	if steering != nil {
		s = *steering
	}
	if followUp != nil {
		f = *followUp
	}
	e.SetQueueModes(s, f)
}
