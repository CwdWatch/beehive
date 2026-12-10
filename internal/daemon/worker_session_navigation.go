package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// sessionNavigationFor snapshots the live session's directory, cwd, depth and lease for a
// replacement's prepare phase.
func (w *Worker) sessionNavigationFor(command string) (*sessionNavigation, error) {
	loop, releaseLoop := w.acquireSessionLoop()
	defer releaseLoop()
	var navigation *sessionNavigation
	err := loop.Do(context.Background(), func(core *SessionCore) error {
		if core == nil || core.Store == nil {
			return fmt.Errorf("Session is still initializing")
		}
		depth := uint64(0)
		if persisted := core.Store.RLMDepth(); persisted != nil {
			depth = uint64(*persisted)
		}
		navigation = &sessionNavigation{CurrentCWD: core.CWD, RLMDepth: depth, AgentDir: w.Config.AgentDir, CurrentSessionPath: core.Store.Path, CurrentLease: w.sessionLease}
		if core.Store.Path != "" {
			navigation.SessionDir = filepath.Dir(core.Store.Path)
		}
		return nil
	})
	return navigation, err
}

func (w *Worker) requireCreatedResponse(command string) *DaemonResponse {
	if err := w.requireCreated(command); err != nil {
		response := responseFailure(nil, command, err.Error(), nil)
		return &response
	}
	return nil
}

// runSessionReplacement retires the live runtime, installs the prepared session, rebuilds the
// engine context from its branch and refreshes every derived surface.
func (w *Worker) runSessionReplacement(ctx context.Context, command string, target *preparedReplacement) DaemonResponse {
	w.replacementGate.Lock()
	defer w.replacementGate.Unlock()
	if target.sourceStore != nil && w.coreSnapshot().storeSlot != &target.sourceStore.published {
		if target.Lease != nil {
			target.Lease.Release()
		}
		return responseFailure(nil, command, "Session changed while preparing fork", nil)
	}
	w.recoveryMu.Lock()
	previousGeneration := w.replacementGeneration.Load()
	state := &sessionReplacementState{generation: w.replacementGeneration.Add(1), done: make(chan struct{})}
	w.replacement.Store(state)
	w.recoveryMu.Unlock()
	installed := false
	defer func() {
		w.recoveryMu.Lock()
		if !installed {
			w.replacementGeneration.Store(previousGeneration)
		}
		w.replacement.Store(nil)
		close(state.done)
		w.recoveryMu.Unlock()
	}()
	pause := w.inputPauses.HoldQueuedWorkPause(command)
	defer w.releaseQueuedWorkPause(pause)
	loop, releaseLoop := w.acquireSessionLoop()
	defer releaseLoop()
	fail := func(err error) DaemonResponse {
		var currentLease *SessionLease
		lookupErr := loop.Do(context.Background(), func(*SessionCore) error { currentLease = w.sessionLease; return nil })
		if lookupErr == nil && target.Lease != nil && target.Lease != currentLease {
			target.Lease.Release()
		}
		if lookupErr != nil {
			err = errors.Join(err, fmt.Errorf("capture current session lease: %w", lookupErr))
		}
		return responseFailure(nil, command, err.Error(), nil)
	}
	if err := w.TeardownForReplacement(ctx); err != nil {
		return fail(err)
	}
	if target.CWD != nil {
		if err := w.RebindWorkerCWD(*target.CWD); err != nil {
			return fail(fmt.Errorf("rebind session cwd: %w", err))
		}
	}
	file := target.File
	mailbox, steering, followUp, err := openInputMailbox(file, nil, w.Config.AgentDir)
	if err != nil {
		return fail(fmt.Errorf("Could not open input mailbox: %w", err))
	}
	if engine, ok := w.Engine.(*AgentSessionEngine); ok {
		steering, followUp, err = restoreInboxMailbox(mailbox, engine, file, steering, followUp)
		if err != nil {
			if mailbox != nil {
				if closeErr := mailbox.Close(); closeErr != nil {
					err = errors.Join(err, fmt.Errorf("close staged input mailbox: %w", closeErr))
				}
			}
			return fail(fmt.Errorf("Could not restore input mailbox: %w", err))
		}
	}
	parked := parkedRowsFromMailbox(mailbox)
	w.recoveryMu.Lock()
	if w.mailbox != nil {
		if err := w.mailbox.Close(); err != nil {
			w.recoveryMu.Unlock()
			if mailbox != nil {
				if closeErr := mailbox.Close(); closeErr != nil {
					err = errors.Join(err, fmt.Errorf("close staged input mailbox: %w", closeErr))
				}
			}
			return fail(fmt.Errorf("Could not close input mailbox: %w", err))
		}
	}
	w.mailbox = mailbox
	w.recoveryMu.Unlock()
	ReadSessionInfo(file.Path)
	activeMS, epoch := file.CompactionClockState()
	branch := file.BranchFileEntries()
	var previousLease *SessionLease
	if err := loop.Do(context.Background(), func(core *SessionCore) error {
		if core == nil {
			return errors.New("Session is still initializing")
		}
		core.RestoreCompactionClock(activeMS, epoch)
		core.Store = file
		clear(w.inboxReadIDs)
		core.setQueues(steering, followUp)
		core.PendingNextTurn = parked
		previousLease, w.sessionLease = w.sessionLease, target.Lease
		return nil
	}); err != nil {
		w.recoveryMu.Lock()
		if w.mailbox == mailbox {
			w.mailbox = nil
		}
		w.recoveryMu.Unlock()
		if mailbox != nil {
			if closeErr := mailbox.Close(); closeErr != nil {
				err = errors.Join(err, fmt.Errorf("close staged input mailbox: %w", closeErr))
			}
		}
		return fail(err)
	}
	installed = true
	if engine, ok := w.Engine.(*AgentSessionEngine); ok {
		w.installWorkerEngineWiring(engine)
	}
	if previousLease != nil && previousLease != target.Lease {
		previousLease.Release()
	}
	engine, ok := w.Engine.(*AgentSessionEngine)
	if ok {
		engine.SetSessionFile(optionalString(file.Path))
		if file.Path != "" {
			_ = engine.RestoreSessionModel(file.Path)
		}
	}
	if rebuilder, ok := w.Engine.(branchContextRebuilder); ok {
		if err := rebuilder.RebuildSessionContext(branch, core.GoalBranchReloadFaithfulBranch); err != nil {
			w.herdr = HerdrReporter{}
			return responseFailure(nil, command, err.Error(), nil)
		}
	}
	if err := w.RefreshReplacedSessionState(ctx); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	w.reseedServiceTierForReplacement()
	if err := w.BindScheduledJobs(ctx); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	w.PrewarmReplacementSession()
	w.PushRosterDelta()
	active := w.coreSnapshot().Busy
	ref := NewHerdrSessionRef(optionalString(file.Path), workerCreateStringPointer(file.SessionID()))
	w.herdr.SessionStarted(active, ref)
	return responseSuccess(nil, command, map[string]any{"cancelled": false})
}

func decodeNavigationPayload(payload json.RawMessage) map[string]any {
	var data map[string]any
	_ = json.Unmarshal(payload, &data)
	if data == nil {
		data = map[string]any{}
	}
	return data
}

// HandleNewSession replaces the live session with a fresh one in the same directory.
func (w *Worker) HandleNewSession(ctx context.Context, payload json.RawMessage) DaemonResponse {
	const command = "new_session"
	if failure := w.requireCreatedResponse(command); failure != nil {
		return *failure
	}
	n, err := w.sessionNavigationFor(command)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	target, err := n.prepareNewSessionPayload(decodeNavigationPayload(payload))
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	return w.runSessionReplacement(ctx, command, target)
}

func replacementPreparationFailure(command string, err error) DaemonResponse {
	var active *SessionAlreadyActiveError
	if errors.As(err, &active) {
		response := createFailureResponse(err)
		response.Type = command
		return response
	}
	response := responseFailure(nil, command, err.Error(), nil)
	var missing missingSessionCWDError
	if errors.As(err, &missing) {
		issue, _ := json.Marshal(map[string]string{"sessionFile": missing.file, "sessionCwd": missing.cwd, "fallbackCwd": missing.fallback})
		response.ErrorInfo = &types.DaemonErrorInfo{Code: "missing_session_cwd", Issue: issue}
	}
	return response
}

// HandleSwitchSession reopens the worker on another saved session file.
func (w *Worker) HandleSwitchSession(ctx context.Context, payload json.RawMessage) DaemonResponse {
	const command = "switch_session"
	if failure := w.requireCreatedResponse(command); failure != nil {
		return *failure
	}
	n, err := w.sessionNavigationFor(command)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	data := decodeNavigationPayload(payload)
	path, _ := data["sessionPath"].(string)
	var override *string
	if cwd, ok := data["cwdOverride"].(string); ok {
		override = &cwd
	}
	target, err := n.prepareSwitchSession(path, override)
	if err != nil {
		return replacementPreparationFailure(command, err)
	}
	return w.runSessionReplacement(ctx, command, target)
}

// HandleImportJSONL copies a transcript into the session directory and switches to it.
func (w *Worker) HandleImportJSONL(ctx context.Context, payload json.RawMessage) DaemonResponse {
	const command = "import_jsonl"
	if failure := w.requireCreatedResponse(command); failure != nil {
		return *failure
	}
	n, err := w.sessionNavigationFor(command)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	target, err := n.prepareImportJSONLPayload(decodeNavigationPayload(payload))
	if err != nil {
		return replacementPreparationFailure(command, err)
	}
	return w.runSessionReplacement(ctx, command, target)
}

// HandleSetSessionCWD records a cwd_change row and reopens the session in the new directory.
func (w *Worker) HandleSetSessionCWD(ctx context.Context, payload json.RawMessage) DaemonResponse {
	const command = "set_session_cwd"
	if failure := w.requireCreatedResponse(command); failure != nil {
		return *failure
	}
	var request struct {
		CWD string `json:"cwd"`
	}
	_ = json.Unmarshal(payload, &request)
	expanded, err := ExpandTilde(request.CWD)
	resolved := ""
	if err == nil {
		resolved, err = filepath.EvalSymlinks(expanded)
	}
	if err == nil {
		resolved, err = filepath.Abs(resolved)
	}
	if err != nil {
		return responseFailure(nil, command, "Not a directory: "+request.CWD, nil)
	}
	if info, statErr := os.Stat(resolved); statErr != nil || !info.IsDir() {
		return responseFailure(nil, command, "Not a directory: "+request.CWD, nil)
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	var sessionPath string
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || session.Store == nil {
			return errors.New("Session is still initializing")
		}
		if session.Busy || session.Compacting {
			return errors.New("Cannot change the working directory while a turn or compaction is running")
		}
		if _, err := session.Store.PersistEntry("cwd_change", sessionEntryFields(map[string]any{"cwd": resolved}), NowISO()); err != nil {
			return err
		}
		sessionPath = session.Store.Path
		return nil
	}); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	reopen, _ := json.Marshal(map[string]any{"sessionPath": sessionPath, "cwdOverride": resolved})
	response := w.HandleSwitchSession(ctx, reopen)
	if !response.Success {
		message := "reopen failed"
		if response.Error != nil {
			message = *response.Error
		}
		return responseFailure(nil, command, message, nil)
	}
	return responseSuccess(nil, command, map[string]any{"cwd": resolved})
}

// waitTurnEnd interrupts the running turn, if any, and waits for it to settle with its aborted
// row suppressed.
func (w *Worker) waitTurnEnd(ctx context.Context) error {
	loop, releaseLoop := w.acquireSessionLoop()
	defer releaseLoop()
	var busy bool
	if err := loop.Do(context.Background(), func(core *SessionCore) error {
		if core == nil {
			return fmt.Errorf("Session is still initializing")
		}
		busy = core.Busy
		if busy {
			core.AbortRequested, core.TurnCancelled, core.SuppressAbortedRow = true, true, true
		}
		return nil
	}); err != nil {
		return err
	}
	if busy {
		w.Engine.AbortInFlightTurn()
	}
	settledErr := w.WaitForSettled(ctx)
	cleanupErr := loop.Do(context.Background(), func(core *SessionCore) error {
		core.SuppressAbortedRow = false
		return nil
	})
	if settledErr == nil {
		return cleanupErr
	}
	if cleanupErr == nil {
		return settledErr
	}
	return errors.Join(settledErr, cleanupErr)
}

// HandleFork replaces the live runtime with a fork of the current session at an entry.
func (w *Worker) HandleFork(ctx context.Context, payload json.RawMessage) DaemonResponse {
	const command = "fork"
	pause := w.inputPauses.HoldQueuedWorkPause(command)
	defer w.releaseQueuedWorkPause(pause)
	var request struct {
		EntryID  string `json:"entryId"`
		Position string `json:"position"`
	}
	_ = json.Unmarshal(payload, &request)
	if err := w.waitTurnEnd(ctx); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	loop, release := w.acquireSessionLoop()
	defer release()
	var sourceStore *SessionFile
	var view *sessionFileSnapshot
	var cwd string
	var hadLease bool
	if err := loop.Do(context.Background(), func(session *SessionCore) error {
		if session == nil || session.Store == nil {
			return errors.New("Session is still initializing")
		}
		sourceStore, cwd, hadLease = session.Store, session.CWD, w.sessionLease != nil
		view = sourceStore.published.Load()
		if view == nil {
			return errors.New("Session is still initializing")
		}
		return nil
	}); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	source := view.detachedSessionFile()
	if view.windowed {
		source.SetWindowView(SessionWindowView{LoadedEntries: view.windowLoadedEntries, RetainedIDs: view.windowRetainedIDs})
		defer source.ClearWindowView()
	}
	forked, selectedText, err := PrepareSessionFork(source, request.EntryID, request.Position, "")
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	if forked.Header.ParentSession != nil && len(forked.Entries) == 0 {
		forked.Header.CWD = cwd
		if forked.Path != "" {
			if err := forked.Rewrite(); err != nil {
				return responseFailure(nil, command, err.Error(), nil)
			}
		}
	}
	var lease *SessionLease
	if hadLease && forked.Path != "" {
		lease, err = AcquireRuntimeSessionLease(forked.Path, w.Config.AgentDir)
		if err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
	}
	response := w.runSessionReplacement(ctx, command, &preparedReplacement{File: forked, Lease: lease, sourceStore: sourceStore})
	if !response.Success {
		return response
	}
	data := map[string]any{"cancelled": false}
	if selectedText != nil {
		data["selectedText"] = *selectedText
	}
	return responseSuccess(nil, command, data)
}

// exportToolRenderer resolves tools against the session's live registry; registered tools have
// no render functions, so the template's generic rendering applies.
type exportToolRenderer struct{ tools map[string]bool }

func (r exportToolRenderer) RenderCall(_, _ string, _ any) *string { return nil }
func (r exportToolRenderer) RenderResult(_, _ string, _ []any, _ any, _ bool) *core.RenderedToolResult {
	return nil
}

func (e *AgentSessionEngine) exportSession(ctx context.Context) *core.AgentSession {
	model, err := e.ResolveModel()
	if err != nil {
		return nil
	}
	if e.EnsureCoreSessionAsync(ctx, model) != nil {
		return nil
	}
	handles := e.BuiltHandles()
	if handles == nil || handles.Session == nil {
		return nil
	}
	return handles.Session.Session
}

// HandleExportHTML renders the session to a standalone HTML file.
func (w *Worker) HandleExportHTML(ctx context.Context, payload json.RawMessage) DaemonResponse {
	const command = "export_html"
	var request struct {
		OutputPath *string `json:"outputPath"`
	}
	_ = json.Unmarshal(payload, &request)
	state := w.coreSnapshot()
	if state.storeSlot == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	view := state.storeSlot.Load()
	if view == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	snapshot := view.detachedSessionFile()
	var leaf *string
	if view.HasActiveLeaf {
		value := view.ActiveLeafID
		leaf = &value
	}
	windowed := view.windowed
	if windowed {
		snapshot.Entries = view.entries[view.windowLoadedEntries:]
	}

	if windowed {
		// Load older rows without expanding the resident window or changing its selected leaf.
		full, err := OpenSessionFile(snapshot.Path)
		if err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
		full.mergeWindowTail(snapshot.Entries)
		snapshot.Entries, snapshot.byID, snapshot.chain = full.Entries, full.byID, full.chain
	}
	var tools []json.RawMessage
	var rendered any
	var systemPrompt *string
	if e, ok := w.Engine.(*AgentSessionEngine); ok {
		if session := e.exportSession(ctx); session != nil {
			tools = session.ExportTools()
			entries := make([]json.RawMessage, 0, len(snapshot.Entries))
			for _, entry := range snapshot.Entries {
				raw, _ := json.Marshal(entry)
				entries = append(entries, raw)
			}
			if out := session.ExportRenderedTools(entries, exportToolRenderer{}); out != nil {
				rendered = out
			}
			systemPrompt = session.TryEditedSystemPrompt()
		}
	}
	path, err := exportHTMLSnapshot(snapshot, leaf, systemPrompt, tools, rendered, request.OutputPath)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	return responseSuccess(nil, command, map[string]any{"path": path})
}

// HandleExportJSONL writes the current branch re-chained into a linear JSONL file.
func (w *Worker) HandleExportJSONL(payload json.RawMessage) DaemonResponse {
	const command = "export_jsonl"
	var request struct {
		OutputPath *string `json:"outputPath"`
	}
	_ = json.Unmarshal(payload, &request)
	state := w.coreSnapshot()
	if state.storeSlot == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	view := state.storeSlot.Load()
	if view == nil {
		return responseFailure(nil, command, "Session is still initializing", nil)
	}
	var snapshot jsonlExportSnapshot
	var err error
	if view.windowed {
		path := view.Path
		snapshot = jsonlExportSnapshot{id: view.SessionID, windowPath: &path}
		if view.HasActiveLeaf {
			leaf := view.ActiveLeafID
			snapshot.leaf = &leaf
		}
	} else {
		snapshot, err = snapshotJSONLExport(view.detachedSessionFile())
	}
	cwd := state.CWD
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	path, err := writeJSONLExport(snapshot, cwd, request.OutputPath)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	return responseSuccess(nil, command, map[string]any{"path": path})
}

// pokeContextTreeRefresh arms the background context-tree walk for the current store.
func (w *Worker) pokeContextTreeRefresh() {
	snapshot := w.coreSnapshot()
	sessionID, file := snapshot.SessionID, snapshot.SessionFilePath
	engine, ok := w.Engine.(*AgentSessionEngine)
	if snapshot.storeSlot == nil || !ok {
		return
	}
	engine.modelRegistryMu.RLock()
	registry := engine.modelRegistry
	engine.modelRegistryMu.RUnlock()
	w.contextTree.PokeRefresh(context.Background(), &sessionID, file, func(ctx context.Context, id, file string) (*CachedContextTreeWalk, error) {
		var snapshots []map[string]any
		if engine.children != nil {
			nowMS := uint64(time.Now().UnixMilli())
			for _, record := range engine.children.ChildSnapshots() {
				snapshots = append(snapshots, record.SnapshotValue(nowMS))
			}
		}
		return walkContextTreeChildren(w.Config.AgentDir, id, snapshots, file, registry)
	})
}

// HandleGetContextTree serves the session root's usage with cached child bodies.
func (w *Worker) HandleGetContextTree() DaemonResponse {
	const command = "get_context_tree"
	if failure := w.requireCreatedResponse(command); failure != nil {
		return *failure
	}
	engine, _ := w.Engine.(*AgentSessionEngine)
	var contextWindow *uint64
	if engine != nil {
		contextWindow = engine.ModelContextWindow()
	}
	label := "main agent"
	var sessionID *string
	var contextUsage map[string]any
	own, total := Usage{}, Usage{}
	var byModel []usageModelBucket
	snapshot := w.coreSnapshot()
	var store *SessionFile
	var windowed bool
	if snapshot.storeSlot != nil {
		if view := snapshot.storeSlot.Load(); view != nil {
			store, windowed = view.detachedSessionFile(), view.windowed
		}
	}

	if store != nil {
		if windowed {
			full, err := OpenSessionFile(store.Path)
			if err != nil {
				return responseFailure(nil, command, err.Error(), nil)
			}
			full.mergeWindowTail(store.Entries)
			full.LeafID, full.leafCleared = store.LeafID, store.leafCleared
			store = full
		}
		if name := store.SessionName(); name != nil {
			label = *name
		}
		contextUsage = StoreContextUsage(store, contextWindow)
		id := store.SessionID()
		sessionID = &id
		branch := runtimeEntries(store.BranchBridged())
		all := runtimeEntries(store.Entries)
		own, total = ComputeOwnAndTotalUsage(branch, all)
		var boundary *usageModelKey
		if model := store.WindowBoundaryModel(); model != nil {
			boundary = &usageModelKey{provider: model[0], id: model[1]}
		}
		byModel = ComputeOwnUsageByModel(branch, all, own, boundary)
	}
	var snapshots []map[string]any
	if engine != nil && engine.children != nil {
		nowMS := uint64(time.Now().UnixMilli())
		for _, record := range engine.children.ChildSnapshots() {
			snapshots = append(snapshots, record.SnapshotValue(nowMS))
		}
	}
	children := w.contextTree.ServeChildren(sessionID, snapshots)
	w.pokeContextTreeRefresh()
	tree := map[string]any{"id": "root", "label": label, "status": "active", "ownUsage": own, "totalUsage": total, "children": children}
	if engine != nil {
		if model, err := engine.SessionModel(); err == nil {
			tree["model"] = map[string]any{"provider": model.Provider, "id": model.ID}
		}
	}
	if contextUsage != nil {
		tree["contextUsage"] = contextUsageWire(contextUsage)
	}
	if byModel != nil {
		tree["ownUsageByModel"] = byModel
	}
	return responseSuccess(nil, command, tree)
}
