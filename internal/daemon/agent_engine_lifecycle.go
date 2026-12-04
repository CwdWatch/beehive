package daemon

import (
	"context"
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

// CoreSessionSkillExpander exposes the behavior required by skill submissions.
type CoreSessionSkillExpander interface{ ExpandSkillSubmission(string) string }

// SetCoreSessionFactory wires model resolution and lazy core-session construction.
func (e *AgentSessionEngine) SetCoreSessionFactory(resolve func() (types.Model, error), build func(context.Context, types.Model) (any, error)) {
	e.buildMu.Lock()
	e.modelResolver = resolve
	e.coreSessionBuilder = build
	e.buildMu.Unlock()
}

// ExpandSkillSubmission resolves and lazily builds the session before expansion.
// If model resolution or session construction fails, the original text passes through.
func (e *AgentSessionEngine) ExpandSkillSubmission(ctx context.Context, text string) string {
	name, args, ok := types.ParseSlashCommand(text)
	bare := ok && strings.HasPrefix(name, "skill:") && strings.TrimSpace(args) == ""
	e.buildMu.Lock()
	resolve, build := e.modelResolver, e.coreSessionBuilder
	e.buildMu.Unlock()
	if resolve == nil || build == nil {
		return text
	}
	model, err := resolve()
	if err != nil {
		return text
	}
	session, err := e.Session(ctx, func(ctx context.Context) (any, error) { return build(ctx, model) })
	if err != nil {
		return text
	}
	expander, ok := session.(CoreSessionSkillExpander)
	if !ok {
		return text
	}
	expanded := expander.ExpandSkillSubmission(text)
	if bare && types.ParseSkillBlock(expanded) != nil {
		return expanded + "\n\n" + BareSkillInvocationInstruction
	}
	return expanded
}
