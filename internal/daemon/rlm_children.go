package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

// RLMChildID is the stable identifier assigned to a child session.
type RLMChildID string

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

type childObservationSource string

const (
	childObservationRoster childObservationSource = "roster"
	childObservationDirect childObservationSource = "direct"
)

type childObservation struct {
	requestOrder     uint64
	workerInstanceID *string
	sequence         *uint64
	source           childObservationSource
}

// newerThan applies the same-process counter ordering and uses request order
// when counters are unavailable. Only direct observations may establish a new worker generation.
func (o childObservation) newerThan(previous *childObservation) bool {
	if previous == nil {
		return true
	}
	if !sameOptionalString(o.workerInstanceID, previous.workerInstanceID) {
		return o.source == childObservationDirect
	}
	if o.sequence != nil && previous.sequence != nil {
		if *o.sequence != *previous.sequence {
			return *o.sequence > *previous.sequence
		}
		if o.source != previous.source {
			return o.source > previous.source
		}
	}
	return o.requestOrder > previous.requestOrder
}

func sameOptionalString(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

type rlmChildRecordExtra struct {
	answerText                 *string
	answerCaptured             bool
	followUpRunning            bool
	repliedSinceTask           bool
	progressNote               *string
	toolUseCount               *uint64
	liveObservation            *childObservation
	directObservationLock      *sync.Mutex
	noticeDelivered            bool
	factory                    bool
	promptAdmitted             bool
	usageRegistrationForgotten bool
	usage                      *ChildUsageRecord
	usageWatchLive             bool
	usageRearm                 bool
	emitLock                   *sync.Mutex
	lastEmittedStatus          *string
	renameLock                 *sync.Mutex
}

type parentTurn struct {
	completed uint64
	running   bool
}

type deletedChild struct {
	rlmChildID      RLMChildID
	activeSessionID string
	sessionID       *string
	sessionName     string
	sessionDir      string
	startedAtMS     uint64
	status          string
	answerPreview   *string
	error           string
}

type rlmChildSessionsExtra struct {
	initOnce              sync.Once
	link                  *SupervisorLink
	agentDir              string
	parentActiveSessionID string
	workerToken           string
	observationRequests   atomic.Uint64
	parentSessionNameMu   sync.Mutex
	parentSessionName     *string
	identityMu            sync.Mutex
	identity              ParentIdentity
	retiredUsageMu        sync.Mutex
	retiredUsage          []*ChildRecord
	pendingSpawnNamesMu   sync.Mutex
	pendingSpawnNames     map[string]struct{}
	deletedChildrenMu     sync.Mutex
	deletedChildren       map[string]deletedChild
	parentTurnMu          sync.Mutex
	parentTurn            parentTurn
	parentTurnChanged     chan struct{}
	settleHookMu          sync.Mutex
	settleHook            func()
	runningMu             sync.Mutex
	running               bool
	runningChanged        chan struct{}
	runningSubscribers    []chan bool
	settleNotify          chan struct{}
	usageSinkMu           sync.RWMutex
	usageSink             ChildUsageSink
	semanticEdgesMu       sync.RWMutex
	semanticEdges         *core.SemanticEdgeRecorder
	modelPolicyMu         sync.RWMutex
	modelRegistry         *core.ModelRegistry
	modelAllowlist        DaemonAllowlist
	workflows             *WorkflowRunRegistry
	workflowMu            sync.Mutex
	workflowSet           *workflowRunSet
}

func (s *rlmChildSessionsExtra) init() {
	s.initOnce.Do(func() {
		s.pendingSpawnNames = map[string]struct{}{}
		s.deletedChildren = map[string]deletedChild{}
		s.parentTurnChanged = make(chan struct{})
		s.runningChanged = make(chan struct{})
		s.settleNotify = make(chan struct{}, 1)
		s.workflows = NewWorkflowRunRegistry()
		s.identity = ParentIdentity{RLMMaxDepth: core.DefaultRlmMaxDepth}
	})
}

// ChildIdentity returns the stable identity fields used by family-addressing APIs.
func (r ChildRecord) ChildIdentity() RLMChildIdentity {
	return RLMChildIdentity{RLMChildID: r.ChildID, ActiveSessionID: r.ActiveSessionID, SessionID: r.SessionID, SessionName: r.SessionName}
}

// DurableSelector chooses a persisted session id when available.
func (r ChildRecord) DurableSelector() string { return DurableChildSelector(r.SessionID, r.ChildID) }

// SetIdentity atomically replaces inherited parent creation inputs.
func (s *rlmChildSessionsExtra) SetIdentity(identity ParentIdentity) {
	s.init()
	s.identityMu.Lock()
	s.identity = identity
	s.identityMu.Unlock()
}

// Identity returns a snapshot of inherited parent creation inputs.
func (s *rlmChildSessionsExtra) Identity() ParentIdentity {
	s.init()
	s.identityMu.Lock()
	defer s.identityMu.Unlock()
	return s.identity
}

// SetParentSessionName stores the parent's display name for default child naming.
func (s *rlmChildSessionsExtra) SetParentSessionName(name *string) {
	s.parentSessionNameMu.Lock()
	defer s.parentSessionNameMu.Unlock()
	s.parentSessionName = name
}

// ParentSessionName returns the current parent display name.
func (s *rlmChildSessionsExtra) ParentSessionName() *string {
	s.parentSessionNameMu.Lock()
	defer s.parentSessionNameMu.Unlock()
	return s.parentSessionName
}

// SetModelPolicy supplies the catalog and effective model policy used by child operations.
func (s *rlmChildSessionsExtra) SetModelPolicy(registry *core.ModelRegistry, allowlist DaemonAllowlist) {
	s.modelPolicyMu.Lock()
	s.modelRegistry = registry
	s.modelAllowlist = allowlist
	s.modelPolicyMu.Unlock()
}

// ModelPolicy returns the child host's current model catalog and policy.
func (s *rlmChildSessionsExtra) ModelPolicy() (*core.ModelRegistry, DaemonAllowlist) {
	s.modelPolicyMu.RLock()
	defer s.modelPolicyMu.RUnlock()
	return s.modelRegistry, s.modelAllowlist
}

// NotifyTurnStarted marks the parent turn active.
func (s *rlmChildSessionsExtra) NotifyTurnStarted() {
	s.init()
	s.parentTurnMu.Lock()
	defer s.parentTurnMu.Unlock()
	s.parentTurn.running = true
}

// NotifyTurnDone advances the completed parent-turn generation and wakes waiters.
func (s *rlmChildSessionsExtra) NotifyTurnDone() uint64 {
	s.init()
	s.parentTurnMu.Lock()
	s.parentTurn.completed++
	s.parentTurn.running = false
	close(s.parentTurnChanged)
	s.parentTurnChanged = make(chan struct{})
	generation := s.parentTurn.completed
	s.parentTurnMu.Unlock()
	return generation
}

// ParentTurnSnapshot returns the completed generation and running state.
func (s *rlmChildSessionsExtra) ParentTurnSnapshot() parentTurn {
	s.init()
	s.parentTurnMu.Lock()
	defer s.parentTurnMu.Unlock()
	return s.parentTurn
}

// SetSettleHook installs the callback invoked after a child settles.
func (s *rlmChildSessionsExtra) SetSettleHook(hook func()) {
	s.init()
	s.settleHookMu.Lock()
	s.settleHook = hook
	s.settleHookMu.Unlock()
}

// SetUsageSink installs the parent-session usage attribution sink for child reports.
func (s *rlmChildSessionsExtra) SetUsageSink(sink ChildUsageSink) {
	s.usageSinkMu.Lock()
	s.usageSink = sink
	s.usageSinkMu.Unlock()
}

// UsageSink returns the current parent-session usage attribution sink.
func (s *rlmChildSessionsExtra) UsageSink() ChildUsageSink {
	s.usageSinkMu.RLock()
	defer s.usageSinkMu.RUnlock()
	return s.usageSink
}

// SetSemanticEdges installs the recorder for child return and cancellation edges.
func (s *rlmChildSessionsExtra) SetSemanticEdges(recorder *core.SemanticEdgeRecorder) {
	s.semanticEdgesMu.Lock()
	s.semanticEdges = recorder
	s.semanticEdgesMu.Unlock()
}

// SemanticEdges returns the current semantic-edge recorder.
func (s *rlmChildSessionsExtra) SemanticEdges() *core.SemanticEdgeRecorder {
	s.semanticEdgesMu.RLock()
	defer s.semanticEdgesMu.RUnlock()
	return s.semanticEdges
}

// RunSettleHook invokes the installed hook without holding its lock.
func (s *rlmChildSessionsExtra) RunSettleHook() {
	s.settleHookMu.Lock()
	hook := s.settleHook
	s.settleHookMu.Unlock()
	if hook != nil {
		go hook()
	}
}

// SetModel updates only the inherited model selector.
func (s *rlmChildSessionsExtra) SetModel(model string) {
	s.identityMu.Lock()
	s.identity.Model = &model
	s.identityMu.Unlock()
}

// SetRLMMaxDepth updates the depth bound inherited by new children.
func (s *rlmChildSessionsExtra) SetRLMMaxDepth(depth uint32) {
	s.identityMu.Lock()
	s.identity.RLMMaxDepth = depth
	s.identityMu.Unlock()
}

// RLMMaxDepth returns the configured bound, defaulting when unset.
func (s *rlmChildSessionsExtra) RLMMaxDepth() uint32 {
	s.identityMu.Lock()
	defer s.identityMu.Unlock()
	if s.identity.RLMMaxDepth == 0 {
		return DefaultRLMMaxDepth
	}
	return s.identity.RLMMaxDepth
}

// ParentModel returns the inherited model selector.
func (s *rlmChildSessionsExtra) ParentModel() *string {
	s.identityMu.Lock()
	defer s.identityMu.Unlock()
	return s.identity.Model
}

// ReserveSpawnName reserves a name until admission succeeds or fails.
func (s *rlmChildSessionsExtra) ReserveSpawnName(name string) bool {
	s.init()
	s.pendingSpawnNamesMu.Lock()
	defer s.pendingSpawnNamesMu.Unlock()
	if _, exists := s.pendingSpawnNames[name]; exists {
		return false
	}
	s.pendingSpawnNames[name] = struct{}{}
	return true
}

// ReleaseSpawnName releases a pending name reservation.
func (s *rlmChildSessionsExtra) ReleaseSpawnName(name string) {
	s.init()
	s.pendingSpawnNamesMu.Lock()
	delete(s.pendingSpawnNames, name)
	s.pendingSpawnNamesMu.Unlock()
}

// markReplied records a reply from a tracked child, addressed by its active session ID.
func (s *SupervisorChildSessions) markReplied(activeSessionID string) bool {
	if activeSessionID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, record := range s.records {
		if record.ActiveSessionID == activeSessionID {
			record.repliedSinceTask = true
			return true
		}
	}
	return false
}

// AnyRunning reports children whose settle funnel has not completed.
func (s *SupervisorChildSessions) AnyRunning() bool {
	for _, r := range s.List() {
		if !r.State.FunnelFired() {
			return true
		}
	}
	return false
}

// AnyAwaitingReply holds parent continuation until child settlement and any owed no-reply notice.
func (s *SupervisorChildSessions) AnyAwaitingReply() bool {
	for _, r := range s.List() {
		if !r.State.FunnelFired() {
			return true
		}
		if verdict, ok := r.State.Verdict(); ok && verdict.Kind == "done" && r.promptAdmitted && !r.factory && !r.repliedSinceTask && !r.noticeDelivered {
			return true
		}
	}
	return false
}

// ChildSnapshots returns creation-ordered child state snapshots.
func (s *SupervisorChildSessions) ChildSnapshots() []ChildRecord { return s.List() }

// ChildIdentities returns creation-ordered family-addressing identities.
func (s *SupervisorChildSessions) ChildIdentities() []RLMChildIdentity {
	rows := s.List()
	out := make([]RLMChildIdentity, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.ChildIdentity())
	}
	return out
}

// RecordDeletedChild saves the settled receipt for a deleted child selector.
func (s *rlmChildSessionsExtra) RecordDeletedChild(child deletedChild) {
	s.init()
	s.deletedChildrenMu.Lock()
	s.deletedChildren[string(child.rlmChildID)] = child
	s.deletedChildrenMu.Unlock()
}

// DeletedChild returns a previously recorded delete receipt.
func (s *rlmChildSessionsExtra) DeletedChild(selector string) (deletedChild, bool) {
	s.deletedChildrenMu.Lock()
	defer s.deletedChildrenMu.Unlock()
	d, ok := s.deletedChildren[selector]
	return d, ok
}

// BeginObservation assigns a monotonic request order for live child reads.
func (s *rlmChildSessionsExtra) BeginObservation() uint64 {
	s.init()
	return s.observationRequests.Add(1)
}

// ReconcileObservation applies only observations newer than the last accepted snapshot.
func (r *ChildRecord) ReconcileObservation(observation childObservation, progress *string, count *uint64) bool {
	if !observation.newerThan(r.liveObservation) {
		return false
	}
	if r.liveObservation != nil && !sameOptionalString(observation.workerInstanceID, r.liveObservation.workerInstanceID) {
		r.progressNote = nil
		r.toolUseCount = nil
	}
	if progress != nil {
		r.progressNote = progress
	}
	r.toolUseCount = count
	r.liveObservation = &observation
	return true
}

// SubscribeRunning returns a channel that receives subsequent running state changes.
func (s *rlmChildSessionsExtra) SubscribeRunning() <-chan bool {
	s.init()
	s.runningMu.Lock()
	defer s.runningMu.Unlock()
	ch := make(chan bool, 1)
	s.runningSubscribers = append(s.runningSubscribers, ch)
	return ch
}

// PublishRunning updates running state and wakes waiters only when it changes.
func (s *rlmChildSessionsExtra) PublishRunning(running bool) {
	s.init()
	s.runningMu.Lock()
	changed := s.running != running
	s.running = running
	if changed {
		close(s.runningChanged)
		s.runningChanged = make(chan struct{})
	}
	s.runningMu.Unlock()
	if changed {
		s.runningMu.Lock()
		for _, ch := range s.runningSubscribers {
			select {
			case ch <- running:
			default:
				select {
				case <-ch:
				default:
				}
				ch <- running
			}
		}
		s.runningMu.Unlock()
	}
}

// NotifySettled wakes quiescence waiters without blocking the settling path.
func (s *rlmChildSessionsExtra) NotifySettled() {
	s.init()
	select {
	case s.settleNotify <- struct{}{}:
	default:
	}
}

// WaitParentTurn waits until a later parent turn completes or timeout expires.
func (s *rlmChildSessionsExtra) WaitParentTurn(generation uint64, timeout time.Duration) bool {
	s.init()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		s.parentTurnMu.Lock()
		if s.parentTurn.completed > generation {
			s.parentTurnMu.Unlock()
			return true
		}
		changed := s.parentTurnChanged
		s.parentTurnMu.Unlock()
		select {
		case <-changed:
		case <-timer.C:
			return false
		}
	}
}

// ChildSessionDir creates and returns the artifact directory for this child.
func (s *rlmChildSessionsExtra) ChildSessionDir(childID string) (string, error) {
	identity := s.Identity()
	s.modelPolicyMu.RLock()
	agentDir := s.agentDir
	s.modelPolicyMu.RUnlock()
	return core.RlmChildSessionDir(agentDir, identity.SessionID, childID)
}

// Command routes one daemon command through the supervisor link with a bounded timeout.
func (s *rlmChildSessionsExtra) Command(command any, timeout time.Duration) (any, error) {
	return s.CommandContext(context.Background(), command, timeout)
}

func (s *rlmChildSessionsExtra) CommandContext(ctx context.Context, command any, timeout time.Duration) (any, error) {
	if s.link == nil {
		return nil, fmt.Errorf("supervisor link is unavailable")
	}
	if cmd, ok := command.(DaemonCommand); ok {
		var fields map[string]json.RawMessage
		if len(cmd.Payload) > 0 {
			if err := json.Unmarshal(cmd.Payload, &fields); err != nil {
				return nil, fmt.Errorf("decode %s command: %w", cmd.Type, err)
			}
		}
		if fields == nil {
			fields = make(map[string]json.RawMessage, 1)
		}
		fields["type"], _ = json.Marshal(cmd.Type)
		command = fields
	}
	return s.link.RequestSuccessContext(ctx, command, timeout)
}

// Entry builds the wire roster row for a retained child record.
func (r ChildRecord) Entry(nowMS uint64) core.RlmSubagentEntry {
	running := r.State.IsRunning() || r.followUpRunning
	active := r.ActiveSessionID
	replied := r.repliedSinceTask
	duration := elapsedMS(nowMS, r.StartedAtMS)
	label := r.Label
	entry := core.RlmSubagentEntry{RlmChildID: r.ChildID, ActiveSessionID: &active, SessionID: r.SessionID, SessionName: r.SessionName, SessionDir: r.SessionDir, Status: rosterStatus(r.State.Status()), ToolUseCount: r.toolUseCount, DurationMS: &duration, AnswerPreview: r.AnswerPreview, RepliedSinceTask: &replied, ProgressNote: r.progressNote, LastActivityAt: &r.StartedAtMS}
	if running {
		entry.Status = "running"
		entry.Activity = &core.RlmSubagentActivity{Kind: "executing"}
	}
	if label != "" {
		entry.Label = &label
	}
	return entry
}

func rosterStatus(status string) string {
	if status == "done" {
		return "completed"
	}
	return status
}

// CollectResult builds the collect envelope for one tracked child.
func (r ChildRecord) CollectResult(nowMS uint64) core.RlmChildResult {
	name, dir := r.SessionName, r.SessionDir
	settled := !r.State.IsRunning() && !r.followUpRunning
	status := r.State.Status()
	if r.followUpRunning {
		status = "running"
	}
	duration := elapsedMS(nowMS, r.StartedAtMS)
	replied := r.repliedSinceTask
	return core.RlmChildResult{RlmChildID: r.ChildID, SessionName: &name, SessionDir: &dir, Status: status, Settled: settled, AnswerPreview: r.AnswerPreview, AnswerText: r.answerText, Error: r.State.Error(), DurationMS: &duration, ToolUseCount: r.toolUseCount, RepliedSinceTask: &replied}
}

// DeletedCollectResult turns a delete receipt into a terminal collect result.
func (d deletedChild) CollectResult(nowMS uint64) core.RlmChildResult {
	name, dir, errText := d.sessionName, d.sessionDir, d.error
	duration := elapsedMS(nowMS, d.startedAtMS)
	return core.RlmChildResult{RlmChildID: string(d.rlmChildID), SessionName: &name, SessionDir: &dir, Status: "cancelled", Settled: true, AnswerPreview: d.answerPreview, Error: &errText, DurationMS: &duration}
}

// ReseedFromLedger restores retained child topology for the current parent session.
func (s *SupervisorChildSessions) ReseedFromLedger(ledger *RLMChildLedger) error {
	if ledger == nil {
		return nil
	}
	identity := s.Identity()
	parent := ""
	if identity.SessionFile != nil {
		parent = *identity.SessionFile
	}
	if parent == "" && identity.SessionID != nil {
		parent, _ = ledger.ResolveLiveSessionPath(*identity.SessionID)
	}
	records, err := ledgerChildRecords(ledger, parent)
	if err != nil {
		return err
	}
	for _, record := range records {
		s.Register(record)
	}
	return nil
}

// ObserveChildUsage appends newly observed child rows to the child's usage cursor and attempts attribution.
func (s *SupervisorChildSessions) ObserveChildUsage(childID string, rows []ChildUsageSessionEntry, sink ChildUsageSink, reportID string) bool {
	record := s.findRecord(childID)
	if record == nil {
		return false
	}
	childID = record.ChildID
	if record.usage == nil {
		record.usage = &ChildUsageRecord{ChildID: childID}
	}
	usage := record.usage
	usage.mu.Lock()
	if usage.primePending {
		usage.mu.Unlock()
		return true
	}
	if len(rows) > len(usage.Rows) {
		for _, row := range rows[len(usage.Rows):] {
			usage.Rows = append(usage.Rows, SessionEntry{Type: row.Type, ID: row.ID, Fields: row.Fields})
		}
	}
	usage.mu.Unlock()
	return EmitChildUsage(usage, reportID, sink)
}

// RefreshRunning publishes whether any tracked child still awaits its settle funnel.
func (s *SupervisorChildSessions) RefreshRunning() { s.PublishRunning(s.AnyRunning()) }

// ensureRLMState initializes per-record synchronization and lifecycle defaults.
func (r *ChildRecord) ensureRLMState() {
	if r.directObservationLock == nil {
		r.directObservationLock = &sync.Mutex{}
	}
	if r.emitLock == nil {
		r.emitLock = &sync.Mutex{}
	}
	if r.renameLock == nil {
		r.renameLock = &sync.Mutex{}
	}
	if r.State.Status() == "" {
		r.State = RunningRunState()
	}
	if r.Retirement == (Retirement{}) {
		r.Retirement = LiveRetirement()
	}
}

// CancelChildRun transitions a running child to cancelled and reports whether it changed.
func (s *SupervisorChildSessions) CancelChildRun(childID string, reason *string) bool {
	s.mu.Lock()
	r := s.records[childID]
	if r == nil || !r.State.IsRunning() {
		s.mu.Unlock()
		return false
	}
	changed := r.State.Apply(RunEvent{Kind: "cancel", Reason: reason})
	s.mu.Unlock()
	if changed {
		s.RefreshRunning()
	}
	return changed
}

// RefuseChildCancel rolls back a cancellation when the worker rejected its stop request.
func (s *SupervisorChildSessions) RefuseChildCancel(childID string) {
	s.mu.Lock()
	r := s.records[childID]
	if r != nil {
		r.State.Apply(RunEvent{Kind: "cancel_refused"})
	}
	s.mu.Unlock()
	if r != nil {
		s.EmitChildUpdate(childID)
		s.RefreshRunning()
	}
}

// RecordCloseCancel records the semantic edge only after a confirmed kill.
func (s *SupervisorChildSessions) RecordCloseCancel(childID string) {
	s.mu.RLock()
	r := s.records[childID]
	s.mu.RUnlock()
	if r != nil {
		s.recordChildCancelled(r, core.ChildCancelledCloseKilled)
	}
}

// CloseChildren applies the requested close reason to every retained child and invokes kill for each.
func (s *SupervisorChildSessions) CloseChildren(reason ChildCloseReason, kill func(ChildRecord, ChildCloseReason) error) error {
	usagePersisted := s.replayRetiredUsage("")
	var closeErr error
	if !usagePersisted {
		closeErr = errors.New("RLM child usage remains owed after retirement; retry close")
	}
	for _, snapshot := range s.List() {
		record := s.Find(snapshot.ChildID)
		if record == nil {
			continue
		}
		record.ensureRLMState()
		record.renameLock.Lock()
		if s.Find(record.ChildID) != record {
			record.renameLock.Unlock()
			continue
		}
		_, alreadyTerminated := record.Retirement.Intent()
		if !alreadyTerminated {
			record.Retirement.Apply(RetirementEvent{Kind: "begin_close"})
			record.noticeDelivered = true
			s.emitChildUsage(record, false)
			wasRunning := record.State.Apply(RunEvent{Kind: "cancel"})
			err := error(nil)
			if kill != nil {
				err = kill(*record, reason)
			}
			if err != nil && !unknownSession(err) {
				if wasRunning {
					record.State.Apply(RunEvent{Kind: "cancel_refused"})
				}
				if closeErr == nil {
					closeErr = err
				}
				record.renameLock.Unlock()
				continue
			}
			if !record.Retirement.Apply(RetirementEvent{Kind: "kill_confirmed", Intent: RetirementIntent{Kind: "close", WasRunning: wasRunning}}) {
				record.renameLock.Unlock()
				continue
			}
			if wasRunning && reason == ChildCloseKilled {
				s.recordChildCancelled(record, core.ChildCancelledCloseKilled)
			}
			s.retainRetiredUsage(record)
			s.emitChildUsage(record, true)
		}
		persisted := s.forgetChildUsage(record)
		s.finishRetirement(record)
		if persisted {
			s.retiredUsageMu.Lock()
			kept := s.retiredUsage[:0]
			for _, retired := range s.retiredUsage {
				if retired != record {
					kept = append(kept, retired)
				}
			}
			s.retiredUsage = kept
			s.retiredUsageMu.Unlock()
		} else {
			s.retainRetiredUsage(record)
			if closeErr == nil {
				closeErr = errors.New("RLM child usage remains owed after retirement; retry close")
			}
		}
		record.renameLock.Unlock()
	}
	s.RefreshRunning()
	s.NotifySettled()
	return closeErr
}

// ObserveLiveState merges a worker summary by generation, sequence, and request order.
func (s *SupervisorChildSessions) ObserveLiveState(childID string, summary map[string]any, order uint64, source childObservationSource) bool {
	s.mu.RLock()
	r := s.records[childID]
	s.mu.RUnlock()
	if r == nil {
		return false
	}
	if source == childObservationDirect {
		r.directObservationLock.Lock()
		defer r.directObservationLock.Unlock()
	} else if !r.directObservationLock.TryLock() {
		return false
	} else {
		defer r.directObservationLock.Unlock()
	}
	obs := childObservation{requestOrder: order, source: source}
	if v, ok := summary["workerInstanceId"].(string); ok && v != "" {
		obs.workerInstanceID = &v
	}
	if n, ok := numberUint(summary["rosterDeltaSequence"]); ok {
		obs.sequence = &n
	}
	var note *string
	if v, ok := summary["progressNote"].(string); ok {
		note = &v
	}
	var count *uint64
	if n, ok := numberUint(summary["toolUseCount"]); ok {
		count = &n
	}
	return r.ReconcileObservation(obs, note, count)
}

// EmitChildUpdate sends a child status snapshot only when its status changed.
func (s *SupervisorChildSessions) EmitChildUpdate(childID string) {
	s.mu.Lock()
	r := s.records[childID]
	if r == nil {
		s.mu.Unlock()
		return
	}
	status := r.State.Status()
	if s.lastNotifiedStatus[childID] == status {
		s.mu.Unlock()
		return
	}
	s.lastNotifiedStatus[childID] = status
	sink := s.childUpdateSink
	snapshot := *r
	s.mu.Unlock()
	if sink != nil {
		sink(snapshot)
	}
}

// SettleChild applies the settle funnel and wakes settle and running observers once.
func (s *SupervisorChildSessions) SettleChild(childID string) bool {
	s.mu.Lock()
	r := s.records[childID]
	if r == nil || !r.State.Apply(RunEvent{Kind: "funnel"}) {
		s.mu.Unlock()
		return false
	}
	s.mu.Unlock()
	s.NotifySettled()
	s.RefreshRunning()
	s.RunSettleHook()
	return true
}

// WaitForSettle returns when notified or when the timeout expires.
func (s *rlmChildSessionsExtra) WaitForSettle(timeout time.Duration) bool {
	s.init()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-s.settleNotify:
		return true
	case <-timer.C:
		return false
	}
}

// SnapshotValue is the context-tree child snapshot of a retained record.
func (r ChildRecord) SnapshotValue(nowMS uint64) map[string]any {
	snapshot := map[string]any{"id": r.ChildID, "activeSessionId": r.ActiveSessionID, "sessionName": r.SessionName, "label": r.Label, "status": r.State.Status(), "durationMs": elapsedMS(nowMS, r.StartedAtMS), "sessionDir": r.SessionDir}
	if r.SessionID != nil {
		snapshot["sessionId"] = *r.SessionID
	}
	if r.Model != "" {
		snapshot["model"] = r.Model
	}
	if r.AnswerPreview != nil {
		snapshot["answerPreview"] = *r.AnswerPreview
	}
	if errText := r.State.Error(); errText != nil {
		snapshot["error"] = *errText
	}
	return snapshot
}
