package daemon

import (
	"context"
	"encoding/json"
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
	goalDriver              atomic.Pointer[core.GoalDriver]
	inboxMu                 sync.Mutex
	inbox                   *core.SessionInbox
	inboxDir                string
	inboxArrivals           []core.InboxMessage
	inboxReadHook           InboxReadHook
	buildMu                 sync.Mutex
	sessionBuildMu          sync.Mutex
	session                 any
	building                *sessionBuild
	buildCancel             context.CancelFunc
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
	modelRegistryMu         sync.RWMutex
	modelRegistry           *core.ModelRegistry
	fauxModelOnce           sync.Once
	fauxModel               *types.Model
	fauxModelErr            error
	modelApply              func(types.Model, string) error
	liveModelMu             sync.RWMutex
	providerTargetModel     *types.Model
	publishedServingModel   atomic.Pointer[servingModelFacts]
	daybreakState           atomic.Pointer[daybreakSnapshot]
	daybreakFlight          atomic.Pointer[daybreakRefreshFlight]
	daybreakEpoch           atomic.Uint64
	daybreakRequested       atomic.Bool
	providerTargetSlot      *core.ProviderTargetSlot
	pluginLastTarget        *types.Model
	pluginHostMu            sync.Mutex
	pluginHost              *core.PluginHost
	requestAuthMu           sync.Mutex
	requestAuth             *core.AuthStorage
	startupScopeMu          sync.RWMutex
	startupScope            *StartupScope
	createResourcesMu       sync.RWMutex
	createResources         CreateSessionResources
	restoredModelMu         sync.RWMutex
	restoredModel           *RestoredSessionModel
	serviceTierMu           sync.RWMutex
	serviceTier             *types.ServiceTier
	autonomousDriverMu      sync.RWMutex
	autonomousDriver        core.AutonomousDriver
	autonomousStateMu       sync.Mutex
	autonomousState         core.AutonomousRuntimeState
	autonomousDriverDefault atomic.Bool
	modelResolver           func() (types.Model, error)
	coreSessionBuilder      func(context.Context, types.Model) (any, error)
	adoptCoreSession        func(any) error
	staleGoalMu             sync.Mutex
	staleGoalTerminal       error
	wiringMu                sync.RWMutex
	workerCallbacks         EngineCallbacks
	rlmProgressNoteEmit     core.RlmProgressNoteEmit
	compactionSummarySink   func(string) bool
	refinementSinkMu        sync.RWMutex
	backgroundRefinement    func(core.PendingRefine)
	rlmUsageStore           any
	progressNoteEmit        func(string) error
	skillSubmissionExpand   func(string) string
	sessionFileMu           sync.RWMutex
	sessionFile             *string
	link                    *SupervisorLink
	children                *SupervisorChildSessions
	childStateMu            sync.Mutex
	childStateChanged       chan struct{}
	manualCompactionAbort   *autoCompactionAbortController
	rlmDepth                atomic.Uint32
	rlmMaxDepth             atomic.Uint32
	goalChildBusyRetry      atomic.Bool
	rlmMaxDepthSource       string
	factoryChild            atomic.Bool
	childTurnReplied        atomic.Bool
	semanticIdentity        *core.SemanticEdgeIdentity
	childScript             *string
	pendingMaxDepthMu       sync.Mutex
	pendingMaxDepth         *uint64
	goalBackoffWakeMu       sync.Mutex
	goalBackoffWakeJobID    *string
	globalMaxDepthWriter    func(uint64) error
	autoCompactionEnabled   atomic.Bool
	autoCompactionAbort     *autoCompactionAbortController
	overflowRecovery        OverflowRecoveryGuard
	turnBoundary            *TurnBoundary
	goalContinuation        *GoalContinuationGate
	autonomousContinuation  *AutonomousContinuationGate
	goalQueuePurge          func() error
	pendingBranch           *sessionBranchRebuild
	reloadedGoalUpdate      json.RawMessage
	ownSummary              map[string]any
	ownSummaryMu            sync.Mutex
	goalContinuationMint    func(context.Context) (*GoalContinuation, error)
	goalContinuationClear   func()
	goalContinuationHandle  func() *atomic.Bool
	goalContinuationRelease func(*atomic.Bool)
	markChildReply          func(string)
	onTurnStart             func()
	onTurnDone              func()
	usageAdopter            func(any) error
	durableSessionAdopter   func(context.Context, any) error
	promptContextBoundaryMu sync.Mutex
	promptContextBoundary   *PromptContextBoundary
}

type sessionBranchRebuild struct {
	entries []types.FileEntry
	reload  core.GoalBranchReload
}

type sessionBuild struct {
	done    chan struct{}
	session any
	err     error
}

// NewAgentSessionEngine returns an engine ready for its first lazy build.
func NewAgentSessionEngine(config AgentEngineConfig) (*AgentSessionEngine, error) {
	selection := EngineModelSelection{Provider: config.Provider, Model: config.Model, APIKey: config.APIKey, Thinking: config.Thinking}
	engine := &AgentSessionEngine{operations: &AgentEngineSessionImpl{}, config: config, lifecycle: NewEngineLifecycle(config.CWD), modelSelection: NewModelSelectionState(selection), turnBoundary: &TurnBoundary{}, goalContinuation: &GoalContinuationGate{}, autonomousContinuation: &AutonomousContinuationGate{}, childStateChanged: make(chan struct{})}
	engine.autonomousDriver = core.NewShellAutonomousDriver(config.CWD)
	engine.autonomousState = core.CreateAutonomousRuntimeState(nil, nil)
	engine.autonomousDriverDefault.Store(true)
	engine.autoCompactionEnabled.Store(true)
	engine.rlmMaxDepth.Store(uint32(DefaultRLMMaxDepth))
	engine.rlmMaxDepthSource = "default"
	engine.sessionFile = config.SessionFile
	socketPath := ""
	if config.SupervisorLink != nil {
		socketPath = config.SupervisorLink.SocketPath
	}
	engine.link = NewSupervisorLink(socketPath)
	if link := config.SupervisorLink; link != nil {
		engine.children = NewSupervisorChildSessions(engine.link, config.AgentDir, link.ActiveSessionID, link.WorkerToken)
		engine.children.SetSettleHook(func() { engine.RetryGoalContinuation() })
	}
	if err := engine.configureCoreSessionFactory(); err != nil {
		return nil, err
	}
	return engine, nil
}

// Session returns the initialized session, invoking build at most once.
func (e *AgentSessionEngine) Session(ctx context.Context, build func(context.Context) (any, error)) (any, error) {
	e.buildMu.Lock()
	if e.session != nil {
		session := e.session
		e.buildMu.Unlock()
		return session, nil
	}
	if e.building != nil {
		flight := e.building
		e.buildMu.Unlock()
		select {
		case <-flight.done:
			return flight.session, flight.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	flight := &sessionBuild{done: make(chan struct{})}
	e.building = flight
	e.stateMu.Lock()
	e.coreState.building = true
	e.publishGoalDriverLocked()
	e.stateMu.Unlock()
	e.buildMu.Unlock()
	session, err := build(ctx)
	if err == nil {
		dir := ""
		if path := e.SessionFile(); path != nil {
			if artifactDir := core.SessionArtifactDirForLog(*path); artifactDir != nil {
				dir = *artifactDir
			}
		}
		e.sessionInboxForDir(dir)
	}
	e.buildMu.Lock()
	if err == nil {
		err = ctx.Err()
	}
	if live, ok := session.(*core.SessionEngine); err == nil && ok {
		if e.pendingBranch != nil {
			err = live.RebuildBranchContext(e.pendingBranch.entries, e.pendingBranch.reload /*publishGoal*/, nil)
		}
		if boundary := e.PromptContextBoundary(); err == nil && boundary != nil {
			var leaf *string
			if !boundary.Empty {
				leaf = &boundary.Leaf
			}
			err = live.Session.RestoreAdmittedPrompt(leaf)
			if err == nil {
				e.FinishPromptContextAdoption(boundary)
			}
		}
		if err == nil {
			e.pendingBranch = nil
		}
	}
	if err == nil {
		e.adoptChildUsage(session)
		e.stateMu.Lock()
		e.session = session
		e.coreState.building = false
		e.publishGoalDriverLocked()
		e.stateMu.Unlock()
	}
	e.buildMu.Unlock()
	if err != nil {
		e.RetireHandles()
		e.SetQuotaPark(nil)
		if live, ok := session.(*core.SessionEngine); ok && live != nil {
			if live.Session != nil {
				live.Session.Close()
			}
			if disposeErr := live.DisposeKernel(context.WithoutCancel(ctx)); disposeErr != nil {
				err = errors.Join(err, disposeErr)
			}
		}
	}
	e.buildMu.Lock()
	if err != nil {
		e.stateMu.Lock()
		e.coreState.building = false
		e.publishGoalDriverLocked()
		e.stateMu.Unlock()
	}
	flight.session, flight.err = session, err
	e.building = nil
	close(flight.done)
	e.buildMu.Unlock()
	return session, err
}

// EnterTurn acquires a live turn seat. It fails after shutdown.
func (e *AgentSessionEngine) EnterTurn() (leave func(), err error) {
	if e.closed.Load() {
		return nil, errors.New("session engine is closed")
	}
	e.seats.Add(1)
	if e.closed.Load() {
		e.seats.Add(^uint64(0))
		return nil, errors.New("session engine is closed")
	}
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
	e.buildMu.Lock()
	e.closed.Store(true)
	if e.buildCancel != nil {
		e.buildCancel()
	}
	e.buildMu.Unlock()
	e.sessionBuildMu.Lock()
	e.ClearInbox()
	e.MarkSessionClosed()
	e.AbortInFlightTurn()
	handles := e.BuiltHandles()
	e.sessionBuildMu.Unlock()
	if handles != nil && handles.Session != nil && handles.Session.Session != nil {
		handles.Session.Session.Close()
	}
	e.pluginHostMu.Lock()
	host := e.pluginHost
	e.pluginHost = nil
	e.pluginHostMu.Unlock()
	if host != nil {
		host.Close()
	}
}
