package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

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
	cwd = filepath.Clean(cwd)
	if e.lifecycle.CWD() == cwd {
		return
	}
	e.lifecycle.SetCWD(cwd)
	core.RegisterProjectDir(cwd)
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

// SetCoreSessionAdopter installs post-build state adoption before publication.
func (e *AgentSessionEngine) SetCoreSessionAdopter(adopt func(any) error) {
	e.buildMu.Lock()
	e.adoptCoreSession = adopt
	e.buildMu.Unlock()
}

// EnsureCoreSessionAsync performs one shared lazy build and publishes only adopted sessions.
func (e *AgentSessionEngine) EnsureCoreSessionAsync(ctx context.Context, model types.Model) error {
	e.sessionBuildMu.Lock()
	defer e.sessionBuildMu.Unlock()
	e.buildMu.Lock()
	build, adopt := e.coreSessionBuilder, e.adoptCoreSession
	e.buildMu.Unlock()
	if build == nil {
		return errors.New("core session builder is not configured")
	}
	_, err := e.Session(ctx, func(ctx context.Context) (any, error) {
		built, err := build(ctx, model)
		if err != nil {
			return nil, err
		}
		if adopt != nil {
			if err := adopt(built); err != nil {
				e.RetireHandles()
				return nil, err
			}
		} else if err := e.AdoptBuiltSession(ctx, built); err != nil {
			e.RetireHandles()
			return nil, err
		}
		return built, nil
	})
	return err
}

// ExpandSkillSubmission resolves and lazily builds the session before expansion.
// If model resolution or session construction fails, the original text passes through.
func (e *AgentSessionEngine) ExpandSkillSubmission(ctx context.Context, text string) string {
	name, args, ok := types.ParseSlashCommand(text)
	bare := ok && strings.HasPrefix(name, "skill:") && strings.TrimSpace(args) == ""
	e.buildMu.Lock()
	resolve := e.modelResolver
	e.buildMu.Unlock()
	if resolve == nil {
		return text
	}
	model, err := resolve()
	if err != nil {
		return text
	}
	if err := e.EnsureCoreSessionAsync(ctx, model); err != nil {
		return text
	}
	e.buildMu.Lock()
	session := e.session
	e.buildMu.Unlock()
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

// QuotaParkPersistence reads the branch's durable quota pause and updates its wake ID.
type QuotaParkPersistence interface {
	LatestQuotaPark(context.Context) (*QuotaParkState, error)
	UpdateQuotaParkJob(context.Context, uint64, uint32, *string) error
}

// QuotaWakeScheduler distinguishes active jobs from cancelled stored jobs.
type QuotaWakeScheduler interface {
	QuotaWakeActive(string) bool
	QuotaWakeExists(string) bool
	CreateQuotaWake(context.Context, uint64) (string, error)
}

// RestoreQuotaPark re-arms only a future pause whose wake was not user-cancelled.
func (e *AgentSessionEngine) RestoreQuotaPark(ctx context.Context, persistence QuotaParkPersistence, scheduler QuotaWakeScheduler) error {
	e.SetQuotaPark(nil)
	persisted, err := persistence.LatestQuotaPark(ctx)
	if err != nil {
		return err
	}
	if persisted == nil {
		return nil
	}
	if persisted.ResumeAtMS <= NowMillis() {
		return nil
	}
	var jobID *string
	if persisted.JobID != nil {
		if scheduler.QuotaWakeActive(*persisted.JobID) {
			id := *persisted.JobID
			jobID = &id
			e.SetQuotaPark(&QuotaParkState{ParkCount: persisted.ParkCount, ResumeAtMS: persisted.ResumeAtMS, JobID: jobID})
			return nil
		}
		if scheduler.QuotaWakeExists(*persisted.JobID) {
			return nil
		}
	}
	created, err := scheduler.CreateQuotaWake(ctx, persisted.ResumeAtMS)
	if err != nil {
		return err
	}
	jobID = &created
	if persisted.JobID == nil || *persisted.JobID != created {
		if err := persistence.UpdateQuotaParkJob(ctx, persisted.ResumeAtMS, persisted.ParkCount, jobID); err != nil {
			return err
		}
	}
	e.SetQuotaPark(&QuotaParkState{ParkCount: persisted.ParkCount, ResumeAtMS: persisted.ResumeAtMS, JobID: jobID})
	return nil
}

// StaleGoalTerminalHandler persists a failed turn and schedules its backoff wake.
type StaleGoalTerminalHandler interface {
	RecordFailedTurn(context.Context, error) (*time.Time, error)
	ScheduleBackoffWake(context.Context, time.Time) bool
}

// StageStaleGoalTerminal defers a rebuild-time failure until durable state is adopted.
func (e *AgentSessionEngine) StageStaleGoalTerminal(err error) {
	e.staleGoalMu.Lock()
	e.staleGoalTerminal = err
	e.staleGoalMu.Unlock()
}

// FlushPendingStaleGoalTerminal persists a staged failure and arms its retry wake.
func (e *AgentSessionEngine) FlushPendingStaleGoalTerminal(ctx context.Context, handler StaleGoalTerminalHandler) {
	e.staleGoalMu.Lock()
	pending := e.staleGoalTerminal
	e.staleGoalTerminal = nil
	e.staleGoalMu.Unlock()
	if pending == nil {
		return
	}
	wakeAt, err := handler.RecordFailedTurn(ctx, pending)
	if err != nil {
		return
	}
	if wakeAt != nil {
		handler.ScheduleBackoffWake(ctx, *wakeAt)
	}
}

// SessionBuildWiring is the worker-owned set of sinks adopted by each core session.
type SessionBuildWiring struct {
	CompactionSummarySink func(string) bool
	RLMUsageStore         any
	ProgressNoteEmit      func(string) error
	RLMProgressNoteEmit   core.RlmProgressNoteEmit
	HostRequestHandlers   *core.HostRequestHandlers
	RLMDepth              uint32
	RLMMaxDepth           uint32
	FactoryChild          bool
	ChildScript           *string
	SemanticSpawn         *SemanticSpawnOrigin
	PendingBranch         []types.FileEntry
	HasPendingBranch      bool
	Resources             CreateSessionResources
	StartupScope          *StartupScope
}

func cloneCreateSessionResources(resources CreateSessionResources) CreateSessionResources {
	cloneString := func(value *string) *string {
		if value == nil {
			return nil
		}
		copy := *value
		return &copy
	}
	resources.SystemPrompt = cloneString(resources.SystemPrompt)
	resources.ExecutionMode = cloneString(resources.ExecutionMode)
	resources.AppendSystemPrompt = append([]string(nil), resources.AppendSystemPrompt...)
	resources.Skills = append([]string(nil), resources.Skills...)
	resources.PromptTemplates = append([]string(nil), resources.PromptTemplates...)
	if resources.Autonomous != nil {
		copy := *resources.Autonomous
		resources.Autonomous = &copy
	}
	return resources
}

func cloneStartupScope(scope StartupScope) StartupScope {
	copy := scope
	copy.Patterns = append([]string(nil), scope.Patterns...)
	copy.ScopedModels = append([]ScopedModel(nil), scope.ScopedModels...)
	for i := range copy.ScopedModels {
		encoded, _ := json.Marshal(copy.ScopedModels[i].Model)
		_ = json.Unmarshal(encoded, &copy.ScopedModels[i].Model)
		if copy.ScopedModels[i].ThinkingLevel != nil {
			level := *copy.ScopedModels[i].ThinkingLevel
			copy.ScopedModels[i].ThinkingLevel = &level
		}
	}
	return copy
}

// ConfigureCreateResources replaces resources supplied by the create request.
func (e *AgentSessionEngine) ConfigureCreateResources(resources CreateSessionResources) {
	resources = cloneCreateSessionResources(resources)
	e.createResourcesMu.Lock()
	e.createResources = resources
	e.createResourcesMu.Unlock()
	if resources.Autonomous != nil {
		e.ConfigureAutonomousRuntime(resources.Autonomous, nil)
	}
}

// CreateResources returns the create-time prompt and runtime resource snapshot.
func (e *AgentSessionEngine) CreateResources() CreateSessionResources {
	e.createResourcesMu.RLock()
	defer e.createResourcesMu.RUnlock()
	return cloneCreateSessionResources(e.createResources)
}

// ConfigureStartupScope replaces the startup model scope and invalidates the model-specific thinking clamp.
func (e *AgentSessionEngine) ConfigureStartupScope(scope StartupScope) {
	copy := cloneStartupScope(scope)
	e.startupScopeMu.Lock()
	e.startupScope = &copy
	e.startupScopeMu.Unlock()
	e.modelSelection.InvalidateEffectiveThinking()
}

// StartupScope returns a snapshot of the startup model scope, if configured.
func (e *AgentSessionEngine) StartupScope() *StartupScope {
	e.startupScopeMu.RLock()
	defer e.startupScopeMu.RUnlock()
	if e.startupScope == nil {
		return nil
	}
	copy := cloneStartupScope(*e.startupScope)
	return &copy
}

// SetCompactionSummarySink installs the live compaction-delta sink.
func (e *AgentSessionEngine) SetCompactionSummarySink(sink func(string) bool) {
	e.wiringMu.Lock()
	e.compactionSummarySink = sink
	e.wiringMu.Unlock()
}

// SetRLMUsageStore installs the usage sink used by child registrations.
func (e *AgentSessionEngine) SetRLMUsageStore(store any) {
	e.wiringMu.Lock()
	e.rlmUsageStore = store
	e.wiringMu.Unlock()
}

// SetProgressNoteEmit installs the worker's accepted-note announcer.
func (e *AgentSessionEngine) SetProgressNoteEmit(emit func(string) error) {
	e.wiringMu.Lock()
	e.progressNoteEmit = emit
	e.wiringMu.Unlock()
}

// SetRLMProgressNoteEmit installs the timestamp-preserving RLM host event sink.
func (e *AgentSessionEngine) SetRLMProgressNoteEmit(emit core.RlmProgressNoteEmit) {
	e.wiringMu.Lock()
	e.rlmProgressNoteEmit = emit
	e.wiringMu.Unlock()
}

// BuildWiring snapshots worker sinks for adoption by a new core session.
func (e *AgentSessionEngine) BuildWiring() SessionBuildWiring {
	e.wiringMu.Lock()
	defer e.wiringMu.Unlock()
	var semantic *SemanticSpawnOrigin
	if e.semanticIdentity != nil {
		copy := *e.semanticIdentity
		semantic = &copy
	}
	var script *string
	if e.childScript != nil {
		v := *e.childScript
		script = &v
	}
	pending := e.pendingBranch
	hasPending := e.hasPendingBranch
	e.pendingBranch = nil
	e.hasPendingBranch = false
	resources := e.CreateResources()
	scope := e.StartupScope()
	return SessionBuildWiring{CompactionSummarySink: e.compactionSummarySink, RLMUsageStore: e.rlmUsageStore, ProgressNoteEmit: e.progressNoteEmit, RLMProgressNoteEmit: e.rlmProgressNoteEmit, HostRequestHandlers: e.ExtraHostHandlers(), RLMDepth: e.rlmDepth.Load(), RLMMaxDepth: e.rlmMaxDepth.Load(), FactoryChild: e.factoryChild.Load(), ChildScript: script, SemanticSpawn: semantic, PendingBranch: pending, HasPendingBranch: hasPending, Resources: resources, StartupScope: scope}
}

// SessionFile returns the current durable session path snapshot.
func (e *AgentSessionEngine) SessionFile() *string {
	e.sessionFileMu.RLock()
	defer e.sessionFileMu.RUnlock()
	if e.sessionFile == nil {
		return nil
	}
	p := *e.sessionFile
	return &p
}

// SetSessionFile replaces the durable session path used by future lazy restores.
func (e *AgentSessionEngine) SetSessionFile(path *string) {
	e.sessionFileMu.Lock()
	defer e.sessionFileMu.Unlock()
	if path == nil {
		e.sessionFile = nil
		return
	}
	copy := *path
	e.sessionFile = &copy
}

// SupervisorLink returns the worker's request link.
func (e *AgentSessionEngine) SupervisorLink() *SupervisorLink { return e.link }

// ChildSessions returns the child registry when this worker is linked to a supervisor.
func (e *AgentSessionEngine) ChildSessions() *SupervisorChildSessions { return e.children }

// CoreSessionLifecycle exposes the hooks adopted when a core session is rebuilt.
type CoreSessionLifecycle interface {
	SetCompactionSummarySink(func(string) bool)
	SetAutoCompactionEnabled(bool)
}

// AdoptBuiltSession installs worker-level seams before publishing restored state.
func (e *AgentSessionEngine) AdoptBuiltSession(ctx context.Context, built any) error {
	e.AdoptHandles(built)
	if handles := e.BuiltHandles(); handles != nil {
		if handles.Goal.Session != nil {
			e.SetRLMUsageStore(core.NewSessionUsageStore(handles.Goal.Session))
		}
		e.FlushPendingMaxDepth(handles.Goal.Session)
		if handles.Goal.Session != nil {
			if err := e.RestoreQuotaParkAfterAdoption(ctx); err != nil {
				return fmt.Errorf("restore provider quota park: %w", err)
			}
		}
	}
	if lifecycle, ok := built.(CoreSessionLifecycle); ok {
		wiring := e.BuildWiring()
		lifecycle.SetCompactionSummarySink(wiring.CompactionSummarySink)
		lifecycle.SetAutoCompactionEnabled(e.autoCompactionEnabled.Load())
	}
	e.wiringMu.RLock()
	usageAdopter, durableAdopter := e.usageAdopter, e.durableSessionAdopter
	e.wiringMu.RUnlock()
	if usageAdopter != nil {
		if err := usageAdopter(built); err != nil {
			return err
		}
	}
	if durableAdopter != nil {
		if err := durableAdopter(ctx, built); err != nil {
			return err
		}
	}
	return nil
}

// SetAutoCompactionEnabled updates the live setting and current built session.
func (e *AgentSessionEngine) SetAutoCompactionEnabled(enabled bool) {
	e.autoCompactionEnabled.Store(enabled)
	e.buildMu.Lock()
	session := e.session
	e.buildMu.Unlock()
	if lifecycle, ok := session.(CoreSessionLifecycle); ok {
		lifecycle.SetAutoCompactionEnabled(enabled)
	}
}

// SetSessionAdoptionHooks installs usage handoff and durable restore callbacks.
func (e *AgentSessionEngine) SetSessionAdoptionHooks(usage func(any) error, durable func(context.Context, any) error) {
	e.wiringMu.Lock()
	e.usageAdopter = usage
	e.durableSessionAdopter = durable
	e.wiringMu.Unlock()
}

// CoreKernelSession provides session-owned terminal and cleanup operations.
type CoreKernelSession interface {
	DisposeKernel(context.Context) error
	BashActivity(context.Context, string, *string, uint64) (any, error)
	FactoryActivity(context.Context, string, *string, *string, *uint64) (any, error)
	RetireSession(context.Context) error
	ReleaseKernel(context.Context) error
}

// RetireSessionRuntime clears adopted per-session state without retiring the worker itself.
func (e *AgentSessionEngine) RetireSessionRuntime(ctx context.Context) error {
	e.sessionBuildMu.Lock()
	defer e.sessionBuildMu.Unlock()
	e.buildMu.Lock()
	session := e.session
	e.session = nil
	e.buildMu.Unlock()
	e.RetireHandles()
	e.ClearInbox()
	e.SetQuotaPark(nil)
	if e.operations != nil {
		e.operations.AbortInFlightTurn()
	}
	if engine, ok := session.(CoreKernelSession); ok {
		return engine.RetireSession(ctx)
	}
	return nil
}

// DisposeKernel tears down the live session's kernel without building a replacement.
func (e *AgentSessionEngine) DisposeKernel(ctx context.Context) error {
	e.buildMu.Lock()
	session := e.session
	e.buildMu.Unlock()
	if engine, ok := session.(CoreKernelSession); ok {
		return engine.DisposeKernel(ctx)
	}
	return nil
}

// BashActivity runs one shell action only against an already-built live session.
func (e *AgentSessionEngine) BashActivity(ctx context.Context, action string, activityID *string, lines uint64) (any, error) {
	e.buildMu.Lock()
	session := e.session
	e.buildMu.Unlock()
	if engine, ok := session.(CoreKernelSession); ok {
		return engine.BashActivity(ctx, action, activityID, lines)
	}
	return nil, errors.New("Kernel is not running")
}

// FactoryActivity runs one factory action without constructing a new kernel.
func (e *AgentSessionEngine) FactoryActivity(ctx context.Context, action string, runID, specID *string, timeoutMS *uint64) (any, error) {
	e.buildMu.Lock()
	session := e.session
	e.buildMu.Unlock()
	if engine, ok := session.(CoreKernelSession); ok {
		return engine.FactoryActivity(ctx, action, runID, specID, timeoutMS)
	}
	return nil, errors.New("Kernel is not running")
}

// ReplayPromptContext restores only messages through the stable boundary and
// returns later accepted user row IDs for persistence de-duplication.
func ReplayPromptContext(boundary *PromptContextBoundary, entries []types.FileEntry) ([]json.RawMessage, []string, error) {
	if boundary == nil {
		return nil, nil, nil
	}
	var prefix []json.RawMessage
	var admitted []string
	afterBoundary := boundary.Empty
	found := boundary.Empty
	for _, entry := range entries {
		if !afterBoundary {
			if boundary.Leaf == entry.ID {
				afterBoundary = true
				found = true
				if entry.Type == "message" {
					raw, err := sessionEntryJSON(entry)
					if err != nil {
						return nil, nil, err
					}
					prefix = append(prefix, raw)
				}
			}
			if !afterBoundary && entry.Type == "message" {
				raw, err := sessionEntryJSON(entry)
				if err != nil {
					return nil, nil, err
				}
				prefix = append(prefix, raw)
			}
			continue
		}
		if entry.ID == boundary.Leaf {
			continue
		}
		if entry.Type == "message" {
			var fields map[string]json.RawMessage
			encoded, _ := json.Marshal(entry.Fields)
			_ = json.Unmarshal(encoded, &fields)
			var role string
			_ = json.Unmarshal(fields["role"], &role)
			if role == "user" && entry.ID != "" {
				admitted = append(admitted, entry.ID)
			}
		}
	}
	if !found {
		return nil, nil, fmt.Errorf("prompt context boundary %s is absent from retained transcript", boundary.Leaf)
	}
	return prefix, admitted, nil
}

func sessionEntryJSON(entry types.FileEntry) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	encoded, err := json.Marshal(entry.Fields)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(encoded, &fields); err != nil {
		return nil, err
	}
	if entry.ID != "" {
		id, _ := json.Marshal(entry.ID)
		fields["id"] = id
	}
	if entry.Type != "" {
		typ, _ := json.Marshal(entry.Type)
		fields["type"] = typ
	}
	if entry.ParentID != nil {
		parent, _ := json.Marshal(*entry.ParentID)
		fields["parentId"] = parent
	}
	if entry.Timestamp != "" {
		timestamp, _ := json.Marshal(entry.Timestamp)
		fields["timestamp"] = timestamp
	}
	return json.Marshal(fields)
}

// CapturePromptContextBoundary snapshots the last durable leaf before admission.
func (e *AgentSessionEngine) CapturePromptContextBoundary(leaf *string) {
	e.promptContextBoundaryMu.Lock()
	defer e.promptContextBoundaryMu.Unlock()
	if leaf == nil {
		e.promptContextBoundary = &PromptContextBoundary{Empty: true}
		return
	}
	e.promptContextBoundary = &PromptContextBoundary{Leaf: *leaf}
}

// PromptContextBoundary returns a stable copy for adoption.
func (e *AgentSessionEngine) PromptContextBoundary() *PromptContextBoundary {
	e.promptContextBoundaryMu.Lock()
	defer e.promptContextBoundaryMu.Unlock()
	if e.promptContextBoundary == nil {
		return nil
	}
	copy := *e.promptContextBoundary
	return &copy
}

// FinishPromptContextAdoption clears only the boundary that was actually adopted.
func (e *AgentSessionEngine) FinishPromptContextAdoption(adopted *PromptContextBoundary) {
	e.promptContextBoundaryMu.Lock()
	defer e.promptContextBoundaryMu.Unlock()
	if adopted == nil || e.promptContextBoundary == nil {
		return
	}
	if e.promptContextBoundary.Empty == adopted.Empty && e.promptContextBoundary.Leaf == adopted.Leaf {
		e.promptContextBoundary = nil
	}
}

// ExtraHostHandlers installs worker operations which must be routed through the supervisor.
func (e *AgentSessionEngine) ExtraHostHandlers() *core.HostRequestHandlers {
	handlers := &core.HostRequestHandlers{}
	e.registerExtraHostHandlers(handlers)
	return handlers
}

func (e *AgentSessionEngine) registerExtraHostHandlers(handlers *core.HostRequestHandlers) {
	core.RegisterKernelNoticeHostHandlers(
		func(notice core.KernelNotice) { e.DispatchKernelNotice(notice) },
		func(notice core.BashConsumedNotice) { e.DispatchBashConsumed(notice) },
		handlers,
	)
	if e.config.SupervisorLink == nil || e.link == nil {
		return
	}
	active := e.config.SupervisorLink.ActiveSessionID
	e.registerWorkflowHostHandlers(handlers, active)
	handlers.Register("goal.control", func(request core.HostRequestPayload) (json.RawMessage, error) {
		var data map[string]any
		if err := json.Unmarshal(request.Data, &data); err != nil {
			return nil, err
		}
		target := active
		if value, ok := data["session"].(string); ok && value != "" {
			target = value
		}
		command := map[string]any{"type": "goal_control", "activeSessionId": target, "op": data["op"], "objective": data["objective"], "tokenBudget": data["token_budget"]}
		result, err := e.link.RequestSuccess(command, 30*time.Second)
		if err != nil {
			return nil, err
		}
		return json.Marshal(result)
	})
	handlers.Register("rlm.session.context", func(request core.HostRequestPayload) (json.RawMessage, error) {
		var data map[string]any
		if err := json.Unmarshal(request.Data, &data); err != nil {
			return nil, err
		}
		target := active
		if value, ok := data["session"].(string); ok && value != "" {
			target = value
		}
		var command map[string]any
		switch data["op"] {
		case "get":
			command = map[string]any{"type": "get_session_context", "activeSessionId": target}
		case "set":
			command = map[string]any{"type": "set_session_context", "activeSessionId": target, "messages": data["messages"]}
		case "prompt":
			mode, _ := data["mode"].(string)
			if mode == "" {
				mode = "followUp"
			}
			command = map[string]any{"type": "prompt", "activeSessionId": target, "message": data["message"], "streamingBehavior": mode}
		case "resume":
			command = map[string]any{"type": "resume_queue", "activeSessionId": target}
		case "compact":
			if target == active {
				return nil, errors.New("use compact.run() to compact this session")
			}
			command = map[string]any{"type": "compact", "activeSessionId": target, "customInstructions": data["instructions"]}
		default:
			return nil, fmt.Errorf("unknown context op %v", data["op"])
		}
		result, err := e.link.RequestSuccess(command, 600*time.Second)
		if err != nil {
			return nil, err
		}
		if object, ok := result.(map[string]any); ok {
			RedactContextProviderBlockDetails(object)
		}
		return json.Marshal(result)
	})
	featureNote := func(feature, outcome string) {
		e.buildMu.Lock()
		live, _ := e.session.(*core.SessionEngine)
		e.buildMu.Unlock()
		if live != nil {
			live.Telemetry.NoteFeatureOutcome(feature, outcome)
		}
	}
	observer := NewLinkAgentObserveController(e.link, active, e.config.SupervisorLink.WorkerToken, &e.ownSummaryMu, &e.ownSummary, e.children, featureNote)
	for name, handler := range core.RegisterAgentObserveHandlers(observer) {
		handlers.Register(name, func(request core.HostRequestPayload) (json.RawMessage, error) {
			var data map[string]any
			if len(request.Data) > 0 {
				if err := json.Unmarshal(request.Data, &data); err != nil {
					return nil, err
				}
			}
			if data == nil {
				data = map[string]any{}
			}
			result, err := handler(data)
			if err != nil {
				return nil, err
			}
			return json.Marshal(result)
		})
	}
	controller := NewLinkAgentMessageController(e.link, active, e.config.SupervisorLink.WorkerToken, &e.ownSummary, &e.ownSummaryMu, e.children)
	marshalReceipt := func(receipt core.AgentMessageReceipt) json.RawMessage {
		target := map[string]any{"activeSessionId": receipt.Target, "sessionId": ""}
		if receipt.TargetSessionID != nil {
			target["sessionId"] = *receipt.TargetSessionID
		}
		if receipt.TargetSessionName != nil && *receipt.TargetSessionName != "" {
			target["sessionName"] = *receipt.TargetSessionName
		}
		if receipt.TargetRuntimeKind != nil && *receipt.TargetRuntimeKind != "" {
			target["runtimeKind"] = *receipt.TargetRuntimeKind
		}
		var role any
		if receipt.ReceiverRole != nil {
			role = receipt.ReceiverRole.String()
		}
		raw, _ := json.Marshal(map[string]any{"id": receipt.ID, "source": "agent_message", "target": target, "message": receipt.Message, "deliveryStatus": receipt.DeliveryStatus.String(), "deliveredAt": receipt.DeliveredAt, "queuedAt": receipt.QueuedAt, "deliveryMode": receipt.DeliveryMode, "receiverRole": role})
		return raw
	}
	handlers.Register("agent_message.list_agents", func(core.HostRequestPayload) (json.RawMessage, error) {
		return nil, errors.New("agent_message.list_agents was removed; use agent_observe.list_agents")
	})
	handlers.Register("agent_message.remind_context", func(request core.HostRequestPayload) (json.RawMessage, error) {
		var data struct {
			Target string `json:"target"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal(request.Data, &data); err != nil {
			return nil, err
		}
		if data.Target == "" || strings.TrimSpace(data.Target) != data.Target {
			return nil, errors.New("agent_message.remind_context target must be an exact active session id")
		}
		var reason core.AgentContextReminderReason
		switch data.Reason {
		case "compact":
			reason = core.AgentContextReminderCompact
		case "release":
			reason = core.AgentContextReminderRelease
		default:
			return nil, errors.New("agent_message.remind_context reason must be compact or release")
		}
		receipt, err := controller.RemindContext(data.Target, reason)
		if err != nil {
			return nil, err
		}
		return marshalReceipt(receipt), nil
	})
	handlers.Register("agent_message.send", func(request core.HostRequestPayload) (json.RawMessage, error) {
		var data struct {
			Target       string `json:"target"`
			Message      string `json:"message"`
			ReceiverRole string `json:"receiver_role"`
			ReceiverName string `json:"receiver_name"`
			Priority     string `json:"priority"`
		}
		if err := json.Unmarshal(request.Data, &data); err != nil {
			return nil, err
		}
		message, err := core.NormalizeAgentSessionMessage(data.Message)
		if err != nil {
			return nil, err
		}
		if data.Priority == "" {
			data.Priority = "default"
		}
		switch data.Priority {
		case "low", "default", "medium", "high":
		default:
			return nil, errors.New("agent_message.send priority must be low, default, medium, or high")
		}
		family, err := controller.Family()
		if err != nil {
			return nil, err
		}
		send := func(member core.AgentFamilyMember) (any, error) {
			role := member.Relationship
			receipt, err := controller.SendAgentMessage(core.AgentMessageSendInput{Target: member.ID, Message: message, ReceiverRole: &role, Priority: data.Priority})
			if err != nil {
				return nil, err
			}
			receiptJSON, err := json.Marshal(receipt)
			if err != nil {
				return nil, err
			}
			e.EmitLateAgentMessage(receipt.ID, string(receiptJSON))
			return json.RawMessage(marshalReceipt(receipt)), nil
		}
		if data.Target == "all" {
			if data.ReceiverRole != "" || data.ReceiverName != "" {
				return nil, errors.New("broadcast cannot be combined with receiver_role/receiver_name")
			}
			receipts := make([]any, 0, len(family))
			for _, member := range family {
				value, err := send(member)
				if err != nil {
					receipts = append(receipts, map[string]any{"target": member.ID, "error": err.Error()})
				} else {
					receipts = append(receipts, value)
				}
			}
			return json.Marshal(map[string]any{"receipts": receipts})
		}
		if data.Target != "" {
			return nil, errors.New("positional agent_message.send targets are not supported; use receiver_role and receiver_name")
		}
		var relation core.AgentFamilyRelationship
		switch data.ReceiverRole {
		case "parent":
			relation = core.AgentFamilyParent
			if data.ReceiverName != "" {
				return nil, errors.New("receiver_name must be omitted for parent messages")
			}
		case "sibling":
			relation = core.AgentFamilySibling
			if strings.TrimSpace(data.ReceiverName) == "" {
				return nil, errors.New("receiver_name is required for sibling messages")
			}
		case "child":
			relation = core.AgentFamilyChild
			if strings.TrimSpace(data.ReceiverName) == "" {
				return nil, errors.New("receiver_name is required for child messages")
			}
		default:
			return nil, errors.New("receiver_role must be parent, sibling, or child")
		}
		var selected *core.AgentFamilyMember
		for i := range family {
			member := &family[i]
			if member.Relationship != relation {
				continue
			}
			if relation != core.AgentFamilyParent && !member.MatchesSelector(strings.TrimSpace(data.ReceiverName)) {
				continue
			}
			if selected != nil {
				return nil, fmt.Errorf("receiver %q is ambiguous", data.ReceiverName)
			}
			selected = member
		}
		if selected == nil {
			return nil, fmt.Errorf("no %s agent matches receiver %q", data.ReceiverRole, data.ReceiverName)
		}
		value, err := send(*selected)
		if err != nil {
			return nil, err
		}
		raw, ok := value.(json.RawMessage)
		if !ok {
			return nil, errors.New("invalid agent message receipt")
		}
		return raw, nil
	})
}
