package daemon

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

const (
	QuotaWakeRetryDelayMS uint64 = 60_000
	QuotaWakeMaxRetries   uint32 = 3
)

// QuotaParkState describes one bounded quota-reset pause.
type QuotaParkState struct {
	ParkCount   uint32  `json:"parkCount"`
	ResumeAtMS  uint64  `json:"resumeAtMs"`
	JobID       *string `json:"jobId,omitempty"`
	WakeRetries uint32  `json:"wakeRetries"`
}

// PromptContextBoundary is the durable context anchor captured at admission.
type PromptContextBoundary struct {
	Empty bool
	Leaf  string
}

// AgentSessionEngine coordinates lazy session construction and turn seats.
// Session construction is single-flight; callers share its result.
type AgentSessionEngine struct {
	buildMu                 sync.Mutex
	session                 any
	buildErr                error
	built                   chan struct{}
	seats                   atomic.Uint64
	closed                  atomic.Bool
	quotaMu                 sync.Mutex
	quota                   *QuotaParkState
	stateMu                 sync.Mutex
	coreState               CoreSessionState
	operations              *AgentEngineSessionImpl
	config                  AgentEngineConfig
	lifecycle               *EngineLifecycle
	modelSelection          *ModelSelectionState
	autonomousDriverMu      sync.RWMutex
	autonomousDriver        core.AutonomousDriver
	autonomousDriverDefault atomic.Bool
	modelResolver           func() (types.Model, error)
	coreSessionBuilder      func(context.Context, types.Model) (any, error)
}

// NewAgentSessionEngine returns an engine ready for its first lazy build.
func NewAgentSessionEngine(config AgentEngineConfig) *AgentSessionEngine {
	selection := EngineModelSelection{Provider: config.Provider, Model: config.Model, APIKey: config.APIKey, Thinking: config.Thinking}
	engine := &AgentSessionEngine{operations: &AgentEngineSessionImpl{}, config: config, lifecycle: NewEngineLifecycle(config.CWD), modelSelection: NewModelSelectionState(selection)}
	engine.autonomousDriver = core.NewShellAutonomousDriver(config.CWD)
	engine.autonomousDriverDefault.Store(true)
	return engine
}

// Session returns the initialized session, invoking build at most once.
func (e *AgentSessionEngine) Session(ctx context.Context, build func(context.Context) (any, error)) (any, error) {
	e.buildMu.Lock()
	if e.built != nil {
		done := e.built
		e.buildMu.Unlock()
		select {
		case <-done:
			return e.session, e.buildErr
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	e.built = make(chan struct{})
	done := e.built
	e.buildMu.Unlock()
	s, err := build(ctx)
	e.buildMu.Lock()
	e.session, e.buildErr = s, err
	close(done)
	e.buildMu.Unlock()
	return s, err
}

// EnterTurn acquires a live turn seat. It fails after shutdown.
func (e *AgentSessionEngine) EnterTurn() (leave func(), err error) {
	if e.closed.Load() {
		return nil, errors.New("session engine is closed")
	}
	e.seats.Add(1)
	var once sync.Once
	return func() { once.Do(func() { e.seats.Add(^uint64(0)) }) }, nil
}

// ActiveTurns reports active turn seats.
func (e *AgentSessionEngine) ActiveTurns() uint64 { return e.seats.Load() }

// SetQuotaPark atomically replaces the current quota pause.
func (e *AgentSessionEngine) SetQuotaPark(state *QuotaParkState) {
	e.quotaMu.Lock()
	defer e.quotaMu.Unlock()
	if state == nil {
		e.quota = nil
		return
	}
	copy := *state
	e.quota = &copy
}

// QuotaPark returns a snapshot of the current pause.
func (e *AgentSessionEngine) QuotaPark() *QuotaParkState {
	e.quotaMu.Lock()
	defer e.quotaMu.Unlock()
	if e.quota == nil {
		return nil
	}
	copy := *e.quota
	return &copy
}

// Close prevents admission of new turn seats.
func (e *AgentSessionEngine) Close() {
	e.closed.Store(true)
	e.MarkSessionClosed()
	e.AbortInFlightTurn()
}
