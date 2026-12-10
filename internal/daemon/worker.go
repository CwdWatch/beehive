package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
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
	if parent := read("parentSessionPath"); parent != "" && ownSessionFile != "" && SameSessionFile(parent, ownSessionFile) {
		return true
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

// Worker is the process-local owner of session state, event delivery, and queued turns.
type Worker struct {
	Config                  WorkerConfig
	Core                    *SessionCore
	publishedCore           atomic.Pointer[SessionSnapshot]
	queueCache              sessionQueueCache
	Mu                      sync.Mutex
	Events                  *EventPump
	Work                    chan struct{}
	Engine                  SessionEngine
	scheduled               *workerScheduledJobs
	scheduledDispatches     sync.Map
	sessionMu               sync.Mutex
	sessionLoop             *sessionLoop
	sessionCancel           context.CancelFunc
	sessionRefs             int
	runnerMu                sync.Mutex
	cancel                  context.CancelFunc
	runContext              context.Context
	runnerDone              chan struct{}
	turnCancel              context.CancelFunc
	shutdownInterrupted     bool
	shutdownMu              sync.Mutex
	shutdownAttempt         chan struct{}
	shutdownComplete        bool
	branchSummaryCancel     context.CancelFunc
	branchSummarySequence   uint64
	stateChanged            chan struct{}
	settledMu               sync.Mutex
	settledChanged          chan struct{}
	registration            atomic.Pointer[RegistrationHandle]
	supervisorClaims        atomic.Int64
	connectionLifecycleMu   sync.Mutex
	connectionListenerClose func() error
	connectionServeClosed   chan struct{}
	connectionClosing       bool
	clientMu                sync.Mutex
	attachedClients         []string
	attachedCount           atomic.Int64
	attachments             map[string][]string
	releasedTokens          map[string]struct{}
	connectionSinks         map[string]*ConnectionSink
	peerGrants              *PeerGrantStore
	sideQuestions           SideQuestionManager
	inputPauses             InputPauseTable
	promptAdmissions        WorkerAdmissions
	recoveryMu              sync.Mutex
	recoveryJournal         *WorkerRecoveryJournal
	mailbox                 *core.Mailbox
	inboxReadIDs            map[string]string
	recoveryJournalReady    bool
	createMu                sync.Mutex
	sessionLease            *SessionLease
	replacementGate         sync.Mutex
	replacementGeneration   atomic.Uint64
	replacement             atomic.Pointer[sessionReplacementState]
	rosterPushes            *RosterPushQueue
	rosterDeltaSequence     atomic.Uint64
	userBash                *UserBash
	agentMessages           *AgentMessageIngest
	contextTree             *ContextTreeCache
	acpMCP                  *core.MCPManager
	eventOutbox             *sessionEventOutbox
	activeCoalescer         *TurnStreamCoalescer
	herdr                   HerdrReporter
	herdrGeneration         atomic.Uint64
}

func (w *Worker) recoveryJournalLocked() (*WorkerRecoveryJournal, error) {
	if w.Config.RecoveryJournalPath == "" {
		return nil, nil
	}
	if w.recoveryJournal != nil {
		return w.recoveryJournal, nil
	}
	journal, err := OpenWorkerRecoveryJournal(w.Config.RecoveryJournalPath)
	if err != nil {
		return nil, err
	}
	w.recoveryJournal = journal
	return journal, nil
}

func (w *Worker) closeRecoveryJournal() error {
	w.recoveryMu.Lock()
	defer w.recoveryMu.Unlock()
	w.recoveryJournalReady = false
	if w.mailbox != nil {
		if err := w.mailbox.Close(); err != nil {
			return err
		}
		w.mailbox = nil
	}
	if w.recoveryJournal == nil {
		return nil
	}
	journal := w.recoveryJournal
	w.recoveryJournal = nil
	return journal.Close()
}

func NewWorker(config WorkerConfig, engine SessionEngine) *Worker {
	w := &Worker{Config: config, Core: NewSessionCore(config.ActiveSessionID), Events: NewEventPump(), Work: make(chan struct{}, 1), Engine: engine, stateChanged: make(chan struct{}), attachments: make(map[string][]string), releasedTokens: make(map[string]struct{}), connectionSinks: make(map[string]*ConnectionSink), peerGrants: NewPeerGrantStore(), connectionServeClosed: make(chan struct{}), userBash: NewUserBash(), agentMessages: NewAgentMessageIngest(), contextTree: NewContextTreeCache()}
	if agentEngine, ok := engine.(*AgentSessionEngine); ok && agentEngine.config.CronStore != nil && agentEngine.config.CronStore.Store != nil {
		hooks := NewQueueHooks(w)
		events := w.Events
		agentEngine.config.CronStore.Store.OnHeartbeatChange(func() { events.Send(HeartbeatsChangedFrame()) })
		store := &workerCronJobStore{AgentCronJobStore: agentEngine.config.CronStore.Store}
		jobs := NewScheduledJobs(store, hooks)
		jobs.SetHeartbeatInboxRoute(w)
		agentEngine.config.CronStore.Scheduled = jobs
		previousMutationHook := agentEngine.config.CronStore.MutationHook
		agentEngine.config.CronStore.MutationHook = func(mutation core.RlmHeartbeatMutation) error {
			if err := jobs.HeartbeatMutation(mutation.Job, mutation.DropQueued); err != nil {
				return err
			}
			if previousMutationHook != nil {
				return previousMutationHook(mutation)
			}
			return nil
		}
		w.scheduled = &workerScheduledJobs{jobs: jobs, store: store, hooks: hooks}
	}
	w.publishLocked()
	return w
}

func (w *Worker) lockCore() { w.Mu.Lock() }

func (w *Worker) publishLocked() {
	previous := w.publishedCore.Load()
	snapshot := snapshotSessionCore(w.Core)
	snapshot.userBash = w.userBash
	snapshot.stateChanged = w.stateChanged
	snapshot.queueView = w.queueCache.viewFor(w.Core)
	snapshot.queuedBashCompletions = w.queueCache.bashCompletions
	w.publishedCore.Store(snapshot)
	if previous != nil && (previous.Busy != snapshot.Busy || previous.Compacting != snapshot.Compacting) {
		w.settledMu.Lock()
		if w.settledChanged != nil {
			close(w.settledChanged)
		}
		w.settledChanged = make(chan struct{})
		w.settledMu.Unlock()
	}
}

func (w *Worker) unlockCore() {
	w.publishLocked()
	w.Mu.Unlock()
}

func (w *Worker) coreSnapshot() *SessionSnapshot {
	if snapshot := w.publishedCore.Load(); snapshot != nil {
		return snapshot
	}
	return &SessionSnapshot{}
}

// Start owns one serial turn loop until ctx is cancelled.
func (w *Worker) acquireSessionLoop() (*sessionLoop, func()) {
	w.sessionMu.Lock()
	if w.sessionLoop == nil {
		ctx, cancel := context.WithCancel(context.Background())
		w.sessionLoop = newGuardedSessionLoop(ctx, w.Core, func(fn func()) { w.lockCore(); defer w.unlockCore(); fn() })
		w.sessionCancel = cancel
	}
	loop := w.sessionLoop
	w.sessionRefs++
	w.sessionMu.Unlock()
	return loop, func() {
		w.sessionMu.Lock()
		w.sessionRefs--
		var cancel context.CancelFunc
		if w.sessionRefs == 0 {
			cancel = w.sessionCancel
			w.sessionLoop, w.sessionCancel = nil, nil
		}
		w.sessionMu.Unlock()
		if cancel != nil {
			cancel()
			<-loop.stopped
		}
	}
}

func (w *Worker) Start(ctx context.Context) error {
	if w == nil || w.Core == nil {
		return fmt.Errorf("worker core is unavailable")
	}
	runCtx, cancel := context.WithCancel(ctx)
	w.runnerMu.Lock()
	w.cancel = cancel
	w.runContext = runCtx
	w.runnerDone = make(chan struct{})
	done := w.runnerDone
	w.runnerMu.Unlock()
	w.rosterPushes = SpawnWorkerRosterPushQueue(w, runCtx.Done())
	SpawnRosterActivityWatch(w.Events, w.rosterPushes, runCtx.Done())
	if engine, ok := w.Engine.(*AgentSessionEngine); ok && engine.children != nil {
		SpawnRunningChildrenWatch(engine.children, w.rosterPushes, runCtx.Done())
	}
	loop, releaseLoop := w.acquireSessionLoop()
	var activeTurnSink *WorkerTurnEventSink
	runner := &TurnRunner{Worker: w, loop: loop, Work: w.Work, Paused: w.inputPauses.Paused, BeforeExecute: func(_ Lane, batch []QueuedItem) error {
		turn := &WorkerTurnInFlight{ID: uuid.NewString()}
		for _, item := range batch {
			if item.InputID != "" {
				turn.InputIDs = append(turn.InputIDs, item.InputID)
			}
			turn.InputIDs = append(turn.InputIDs, item.InputIDs...)
		}
		if err := w.checkpointTurnBoundary(turn, "turn_started"); err != nil {
			return err
		}
		if err := w.checkpointQueueRecovery(QueueCheckpoint{Admitted: true, Operation: "turn_started"}); err != nil {
			return err
		}
		if engine, ok := w.Engine.(*AgentSessionEngine); ok {
			engine.beginChildTurn()
		}
		w.signalStateChanged()
		return nil
	}, AfterExecute: func(_ Lane, batch []QueuedItem, settle TurnSettle, moreQueued bool) error {
		for _, item := range batch {
			if item.AdmissionID != nil {
				w.promptAdmissions.clear(*item.AdmissionID)
			}
		}
		if activeTurnSink != nil {
			activeTurnSink.CloseRunBoundary(settle, moreQueued)
			activeTurnSink = nil
		}
		if err := w.checkpointTurnBoundary(nil, "turn_end"); err != nil {
			return err
		}
		if err := w.checkpointQueueRecovery(QueueCheckpoint{Operation: "turn_end"}); err != nil {
			return err
		}
		w.reportChildTurnEnd(runCtx, batch, settle)
		w.signalStateChanged()
		return nil
	}, Execute: func(ctx context.Context, lane Lane, batch []QueuedItem) TurnSettle {
		return w.executeTurn(ctx, lane, batch, &activeTurnSink)
	}}
	go func() {
		defer close(done)
		defer releaseLoop()
		if err := runner.Run(runCtx); err != nil {
			log.Printf("turn runner stopped: %v", err)
		}
	}()
	if engine, ok := w.Engine.(*AgentSessionEngine); ok {
		engine.SetInboxReadHook(func(inbox *core.SessionInbox, toolCallID string, messages []core.InboxMessage) {
			generation := w.replacementGeneration.Load()
			w.recoveryMu.Lock()
			ids := inboxReadMailboxIDs(w.mailbox, messages)
			w.recoveryMu.Unlock()
			if len(ids) > 0 {
				loop, release := w.acquireSessionLoop()
				err := loop.Do(context.Background(), func(*SessionCore) error {
					if w.replacement.Load() != nil || w.replacementGeneration.Load() != generation {
						return nil
					}
					if w.inboxReadIDs == nil {
						w.inboxReadIDs = make(map[string]string)
					}
					for _, id := range ids {
						w.inboxReadIDs[id] = toolCallID
					}
					return nil
				})
				release()
				if err != nil {
					log.Printf("record inbox reads: %v", err)
				}
			}
			if w.WithdrawDrainedInboxNotice(engine, inbox) {
				w.emitActionUpdateFresh()
			}
		})
		spawn_inbox_reminder(runCtx, engine, w)
		go w.runGoalWatchdog(runCtx, engine)
		go w.watchForStalledTurn(runCtx, os.Stderr)
	}
	return nil
}

func (w *Worker) executeTurn(ctx context.Context, lane Lane, batch []QueuedItem, activeTurnSink **WorkerTurnEventSink) TurnSettle {
	var parked []parkedTurnRow
	if len(batch) > 0 {
		parked = batch[0].parkedRows
	}
	sink := newWorkerTurnEventSink(w, batch, lane)
	if len(parked) > 0 {
		queued := sink.batch
		sink.batch = make([]QueuedItem, 0, len(parked)+len(queued))
		for _, row := range parked {
			sink.batch = append(sink.batch, QueuedItem{InputID: row.InputID, CustomMessage: row.Row})
		}
		sink.batch = append(sink.batch, queued...)
	}
	sink.parkedCount = len(parked)
	*activeTurnSink = sink
	if w.Engine == nil {
		return sink.Finish(fmt.Errorf("session engine is unavailable"))
	}
	if len(batch) == 0 {
		return sink.Finish(nil)
	}
	turnCtx, turnCancel := context.WithCancel(ctx)
	loop, release := w.acquireSessionLoop()
	defer release()
	fileBacked := false
	var promptContextLeaf *string
	var generation string
	var replacementGeneration uint64
	admitted := false
	if err := loop.Do(context.Background(), func(core *SessionCore) error {
		if core.TurnCancelled || core.ShutdownRequested {
			return nil
		}
		admitted = true
		generation = core.Generation
		replacementGeneration = w.replacementGeneration.Load()
		w.turnCancel = turnCancel
		if store := core.Store; store != nil {
			fileBacked = store.Path != ""
			promptContextLeaf = store.ActiveLeafID()
		}
		return nil
	}); err != nil {
		turnCancel()
		return sink.Finish(err)
	}
	if !admitted {
		turnCancel()
		return sink.Finish(nil)
	}
	defer func() {
		turnCancel()
		if err := loop.Do(context.Background(), func(core *SessionCore) error {
			if core.Generation == generation && w.replacementGeneration.Load() == replacementGeneration {
				w.turnCancel = nil
			}
			return nil
		}); err != nil {
			log.Printf("clear turn cancellation: %v", err)
		}
	}()
	if len(batch) == 1 && len(batch[0].CustomMessage) == 0 {
		command := parsePromptSessionCommand(batch[0].Message)
		if command != nil && (command.Name == "refine" || command.Name == "autonomous") {
			return sink.Finish(w.executeWorkerSessionCommand(turnCtx, command, sink))
		}
		if command != nil && command.Name == "compact" {
			echo, err := EngineEventValue("custom_message", map[string]any{"message": customMessageValue(sessionCommandRow(command, sessionSlashCommandType, command.Text, false, "", ""))})
			if err != nil || !sink.Emit(echo) {
				return sink.Finish(err)
			}
			fields := map[string]any{}
			if command.Args != "" {
				fields["customInstructions"] = command.Args
			}
			payload, err := json.Marshal(fields)
			if err != nil {
				return sink.Finish(err)
			}
			response := w.handleCompaction(turnCtx, payload, compactionQueued)
			if !response.Success && response.Error != nil {
				row := sessionCommandFailureRow(command, fmt.Errorf("%s", *response.Error))
				event, encodeErr := EngineEventValue("custom_message", map[string]any{"message": customMessageValue(row)})
				if encodeErr != nil || !sink.Emit(event) {
					return sink.Finish(encodeErr)
				}
				return sink.Finish(fmt.Errorf("%s", *response.Error))
			}
			return sink.Finish(nil)
		}
	}
	if fileBacked {
		if agentEngine, ok := w.Engine.(*AgentSessionEngine); ok {
			agentEngine.CapturePromptContextBoundary(promptContextLeaf)
		}
	}
	go func() {
		ticker := time.NewTicker(UpdateFlushInterval)
		defer ticker.Stop()
		for {
			select {
			case <-turnCtx.Done():
				return
			case <-ticker.C:
				if !sink.flushPending() {
					return
				}
			}
		}
	}()
	request := promptRequest(batch[0], batch[1:], lane)
	for _, row := range parked {
		request.ParkedRows = append(request.ParkedRows, append(json.RawMessage(nil), row.Row...))
	}
	err := w.Engine.RunPrompt(turnCtx, request, func(event EngineEvent) bool {
		return turnCtx.Err() == nil && sink.Emit(event)
	})
	if turnCtx.Err() != nil {
		if commitErr := loop.Do(context.Background(), func(core *SessionCore) error {
			if core.Generation == generation && w.replacementGeneration.Load() == replacementGeneration {
				core.TurnCancelled = true
			}
			return nil
		}); commitErr != nil {
			return sink.Finish(commitErr)
		}
		err = nil
	}
	return sink.Finish(err)
}

func (w *Worker) Stop() {
	_ = w.stop(context.Background())
}

func (w *Worker) stop(ctx context.Context) error {
	w.runnerMu.Lock()
	cancel, done := w.cancel, w.runnerDone
	w.runnerMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// SetRegistration installs the supervisor registration callback.
func (w *Worker) SetRegistration(handle *RegistrationHandle) {
	w.registration.Store(handle)
}

// SessionCreated publishes the durable session id to the supervisor registration loop.
func (w *Worker) SessionCreated(sessionID string) {
	registration := w.registration.Load()
	if registration != nil {
		registration.NotifySessionCreated(sessionID)
	}
}

func (w *Worker) EventPump() *EventPump        { return w.Events }
func (w *Worker) SessionCore() SessionCore     { return w.Snapshot() }
func (w *Worker) EngineRuntime() SessionEngine { return w.Engine }

// ClaimSupervisor records an authenticated supervisor connection.
func (w *Worker) ClaimSupervisor() { w.supervisorClaims.Add(1) }
func (w *Worker) ReleaseSupervisor() {
	for {
		count := w.supervisorClaims.Load()
		if count <= 0 || w.supervisorClaims.CompareAndSwap(count, count-1) {
			return
		}
	}
}
func (w *Worker) SupervisorClaims() int64 { return w.supervisorClaims.Load() }

// RegisterConnection records the per-connection sink unless its token was released.
func (w *Worker) RegisterConnection(token string, sink *ConnectionSink) bool {
	if token == "" || sink == nil {
		return false
	}
	w.clientMu.Lock()
	defer w.clientMu.Unlock()
	if _, released := w.releasedTokens[token]; released {
		return false
	}
	w.connectionSinks[token] = sink
	return true
}

// RetainSessionClients binds attached client IDs to a connection token.
func (w *Worker) RetainSessionClients(token string, clientIDs []string) bool {
	w.clientMu.Lock()
	defer w.clientMu.Unlock()
	if _, released := w.releasedTokens[token]; released {
		return false
	}
	for _, id := range clientIDs {
		if !containsString(w.attachments[token], id) {
			w.attachments[token] = append(w.attachments[token], id)
		}
		if !containsString(w.attachedClients, id) {
			w.attachedClients = append(w.attachedClients, id)
		}
	}
	w.attachedCount.Store(int64(len(w.attachedClients)))
	return true
}

// ReleaseSessionClients drops attach retention without retiring the connection token.
func (w *Worker) ReleaseSessionClients(token string) {
	w.clientMu.Lock()
	ids := w.attachments[token]
	delete(w.attachments, token)
	retained := make(map[string]struct{})
	for _, other := range w.attachments {
		for _, id := range other {
			retained[id] = struct{}{}
		}
	}
	for _, id := range ids {
		if _, held := retained[id]; !held {
			w.attachedClients = removeString(w.attachedClients, id)
		}
	}
	w.attachedCount.Store(int64(len(w.attachedClients)))
	w.clientMu.Unlock()
	select {
	case w.Work <- struct{}{}:
	default:
	}
}

// ReleaseConnection retires its sink and removes only client attachments no other connection holds.
func (w *Worker) ReleaseConnection(token string) {
	w.clientMu.Lock()
	if _, done := w.releasedTokens[token]; done {
		w.clientMu.Unlock()
		return
	}
	w.releasedTokens[token] = struct{}{}
	sink := w.connectionSinks[token]
	delete(w.connectionSinks, token)
	ids := w.attachments[token]
	delete(w.attachments, token)
	retained := make(map[string]struct{})
	for _, other := range w.attachments {
		for _, id := range other {
			retained[id] = struct{}{}
		}
	}
	if len(ids) > 0 {
		attached := w.attachedClients[:0]
		for _, id := range w.attachedClients {
			if _, held := retained[id]; held {
				attached = append(attached, id)
			} else {
				found := false
				for _, released := range ids {
					if released == id {
						found = true
						break
					}
				}
				if !found {
					attached = append(attached, id)
				}
			}
		}
		w.attachedClients = attached
	}
	w.attachedCount.Store(int64(len(w.attachedClients)))
	w.clientMu.Unlock()
	if sink != nil {
		sink.MarkClosed()
	}
}

// CleanupConnections closes every registered outbound sink before shutdown proceeds.
func (w *Worker) CleanupConnections() {
	w.clientMu.Lock()
	sinks := make([]*ConnectionSink, 0, len(w.connectionSinks))
	tokens := make([]string, 0, len(w.connectionSinks))
	for token, sink := range w.connectionSinks {
		tokens = append(tokens, token)
		sinks = append(sinks, sink)
	}
	w.clientMu.Unlock()
	for _, token := range tokens {
		w.ReleaseConnection(token)
	}
	for _, sink := range sinks {
		sink.MarkClosed()
	}
}

func cloneQueuedItem(item QueuedItem) QueuedItem {
	cloneString := func(value *string) *string {
		if value == nil {
			return nil
		}
		copy := *value
		return &copy
	}
	item.Preview = cloneString(item.Preview)
	item.AgentMessage = cloneString(item.AgentMessage)
	item.QueueKey = cloneString(item.QueueKey)
	item.AdmissionID = cloneString(item.AdmissionID)
	item.CustomMessage = append(json.RawMessage(nil), item.CustomMessage...)
	item.Images = append([]PromptImage(nil), item.Images...)
	item.InputIDs = append([]string(nil), item.InputIDs...)
	item.parkedRows = append([]parkedTurnRow(nil), item.parkedRows...)
	for i := range item.parkedRows {
		item.parkedRows[i].Row = append(json.RawMessage(nil), item.parkedRows[i].Row...)
	}
	return item
}

// signalStateChanged wakes observers without allowing a slow observer to block the worker.
func (w *Worker) signalStateChanged() {
	loop, release := w.acquireSessionLoop()
	defer release()
	if err := loop.Do(context.Background(), func(*SessionCore) error {
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		return nil
	}); err != nil {
		log.Printf("signal session state: %v", err)
	}
}

// WaitIdle waits until no turn is running and both queue lanes are empty.
func (w *Worker) WaitIdle(ctx context.Context) error {
	if w == nil || w.Core == nil {
		return fmt.Errorf("worker core is unavailable")
	}
	for {
		snapshot := w.coreSnapshot()
		idle := !snapshot.Busy && !snapshot.Compacting && snapshot.SteeringCount == 0 && snapshot.FollowUpCount == 0
		changed := snapshot.stateChanged
		if idle {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// SetCompacting publishes compaction state to idle waiters.
func (w *Worker) SetCompacting(compacting bool) error {
	if w == nil || w.Core == nil {
		return fmt.Errorf("worker core is unavailable")
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	return loop.Do(context.Background(), func(core *SessionCore) error {
		core.Compacting = compacting
		close(w.stateChanged)
		w.stateChanged = make(chan struct{})
		return nil
	})
}

func (w *Worker) Snapshot() SessionCore {
	loop, release := w.acquireSessionLoop()
	defer release()
	var snapshot SessionCore
	if err := loop.Do(context.Background(), func(core *SessionCore) error {
		snapshot = cloneSessionCore(core)
		return nil
	}); err != nil {
		log.Printf("snapshot session: %v", err)
	}
	return snapshot
}

// cloneSessionCore copies mutable core-owned data. Store has its own publisher.
func cloneSessionCore(core *SessionCore) SessionCore {
	if core == nil {
		return SessionCore{}
	}
	copy := *core
	copy.queues.steering = make([]QueuedItem, len(core.steeringItems()))
	for i, item := range core.steeringItems() {
		copy.queues.steering[i] = cloneQueuedItem(item)
		copy.queues.steering[i].Done = nil
	}
	copy.queues.followUp = make([]QueuedItem, len(core.followUpItems()))
	for i, item := range core.followUpItems() {
		copy.queues.followUp[i] = cloneQueuedItem(item)
		copy.queues.followUp[i].Done = nil
	}
	if core.RunningToolCalls != nil {
		copy.RunningToolCalls = make(map[string]struct{}, len(core.RunningToolCalls))
		for k := range core.RunningToolCalls {
			copy.RunningToolCalls[k] = struct{}{}
		}
	}
	if core.RunningAdmissionIDs != nil {
		copy.RunningAdmissionIDs = make(map[string]struct{}, len(core.RunningAdmissionIDs))
		for k := range core.RunningAdmissionIDs {
			copy.RunningAdmissionIDs[k] = struct{}{}
		}
	}
	copy.LastActionSnapshot = cloneRaw(core.LastActionSnapshot)
	copy.ActiveAction = cloneRaw(core.ActiveAction)
	copy.RLMChildID = cloneString(core.RLMChildID)
	copy.ParentActiveSessionID = cloneString(core.ParentActiveSessionID)
	copy.ParentSessionID = cloneString(core.ParentSessionID)
	copy.ChildScript = cloneString(core.ChildScript)
	copy.ServiceTier = cloneString(core.ServiceTier)
	copy.ActiveServiceTier = cloneString(core.ActiveServiceTier)
	copy.CompactionEpoch = cloneString(core.CompactionEpoch)
	if core.ScopedModels != nil {
		copy.ScopedModels = make([]json.RawMessage, len(core.ScopedModels))
		for i, v := range core.ScopedModels {
			copy.ScopedModels[i] = cloneRaw(v)
		}
	}
	if core.PendingNextTurn != nil {
		copy.PendingNextTurn = append([]parkedTurnRow(nil), core.PendingNextTurn...)
		for i := range copy.PendingNextTurn {
			copy.PendingNextTurn[i].Row = cloneRaw(copy.PendingNextTurn[i].Row)
		}
	}
	return copy
}
