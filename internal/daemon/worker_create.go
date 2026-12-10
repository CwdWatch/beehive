package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// activeSessionIDOf reads the active session identifier from a create payload.
func activeSessionIDOf(payload []byte) string {
	var value struct {
		ActiveSessionID string `json:"activeSessionId"`
	}
	if json.Unmarshal(payload, &value) != nil {
		return ""
	}
	return value.ActiveSessionID
}

// workerServerCapabilities advertises the factory lane only when the settings opt-in is enabled.
func workerServerCapabilities(agentDir string) []types.DaemonServerCapability {
	return AdvertisedFactoryCapabilities(DefaultServerCapabilities(), core.FactoryEnabled(agentDir))
}

// CreatePayloadRLMDepth parses the optional RLM depth limits without truncation.
func CreatePayloadRLMDepth(payload json.RawMessage) (*uint32, *uint32, error) {
	var values map[string]json.RawMessage
	if err := json.Unmarshal(payload, &values); err != nil {
		return nil, nil, err
	}
	parse := func(key string) (*uint32, error) {
		raw, ok := values[key]
		if !ok || string(raw) == "null" {
			return nil, nil
		}
		var number json.Number
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var decoded any
		if err := decoder.Decode(&decoded); err != nil {
			return nil, fmt.Errorf("create %s must be a non-negative integer", key)
		}
		number, ok = decoded.(json.Number)
		if !ok {
			return nil, fmt.Errorf("create %s must be a non-negative integer", key)
		}
		integer, err := number.Int64()
		if err != nil || integer < 0 || integer > math.MaxUint32 {
			return nil, fmt.Errorf("create %s must be a non-negative integer", key)
		}
		value := uint32(integer)
		return &value, nil
	}
	depth, err := parse("rlmDepth")
	if err != nil {
		return nil, nil, err
	}
	maxDepth, err := parse("rlmMaxDepth")
	return depth, maxDepth, err
}

// CreateRequest contains the validated, worker-local portion of a create command.
// Engine-specific resource decoding is deliberately applied by the create handler.
type CreateRequest struct {
	SessionPath           *string
	NoSession             bool
	Name                  *string
	FlaggedModel          bool
	RequestedThinking     *string
	CWD                   string
	SessionDir            string
	RLMDepth              *uint32
	RLMMaxDepth           *uint32
	ParentSessionPath     *string
	RLMChildID            *string
	ParentActiveSessionID *string
	ParentSessionID       *string
	SemanticSpawn         *SemanticSpawnOrigin
	FactoryChild          bool
	Thinking              *string
	ChildScript           *string
	SpawnedByRequestID    *string
	ServiceTier           *types.ServiceTier
}

// PrepareCreateRequest validates the payload's paths, thinking level, recursion
// limits and runtime identity before any session file is opened.
func PrepareCreateRequest(payload json.RawMessage, agentDir string) (CreateRequest, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return CreateRequest{}, err
	}
	if fields == nil {
		fields = map[string]json.RawMessage{}
	}
	stringField := func(key string) *string { return workerCreateRawString(fields[key]) }
	boolField := func(key string) bool { var v bool; _ = json.Unmarshal(fields[key], &v); return v }
	expand := func(key string) (*string, error) {
		value := stringField(key)
		if value == nil {
			return nil, nil
		}
		path, err := ExpandTilde(*value)
		if err != nil {
			return nil, err
		}
		return &path, nil
	}
	sessionPath, err := expand("sessionPath")
	if err != nil {
		return CreateRequest{}, err
	}
	cwd := "/"
	if value := stringField("cwd"); value != nil {
		cwd = *value
	}
	sessionDir, err := expand("sessionDir")
	if err != nil {
		return CreateRequest{}, err
	}
	if sessionDir == nil {
		value, e := SessionsDir(agentDir)
		if e != nil {
			return CreateRequest{}, e
		}
		sessionDir = &value
	}
	thinking, err := createThinkingLevel(fields)
	if err != nil {
		return CreateRequest{}, err
	}
	depth, maxDepth, err := CreatePayloadRLMDepth(payload)
	if err != nil {
		return CreateRequest{}, err
	}
	var serviceTier *types.ServiceTier
	if raw, ok := fields["serviceTier"]; ok && string(raw) != "null" {
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return CreateRequest{}, fmt.Errorf("create serviceTier must be a string")
		}
		tier := types.ServiceTier(value)
		switch tier {
		case types.ServiceTierAuto, types.ServiceTierDefault, types.ServiceTierFlex, types.ServiceTierScale, types.ServiceTierPriority:
			serviceTier = &tier
		default:
			return CreateRequest{}, fmt.Errorf("invalid service tier %q", value)
		}
	}
	req := CreateRequest{SessionPath: sessionPath, NoSession: boolField("noSession"), Name: stringField("name"), FlaggedModel: stringField("model") != nil, RequestedThinking: thinking, CWD: cwd, SessionDir: *sessionDir, RLMDepth: depth, RLMMaxDepth: maxDepth, ParentSessionPath: stringField("parentSessionPath"), Thinking: thinking, ChildScript: stringField("childScript"), SpawnedByRequestID: stringField("spawnedByRequestId"), ServiceTier: serviceTier}
	if req.NoSession && req.SessionPath != nil {
		return CreateRequest{}, fmt.Errorf("Session cannot be both no-session and session-pathed")
	}
	var metadata map[string]json.RawMessage
	if raw := fields["runtimeMetadata"]; len(raw) != 0 {
		_ = json.Unmarshal(raw, &metadata)
	}
	if _, ok := metadata["factory"]; ok {
		req.FactoryChild = true
	}
	var kind string
	_ = json.Unmarshal(metadata["kind"], &kind)
	if kind == "subagent" {
		req.RLMChildID = workerCreateRawString(metadata["rlmChildId"])
		req.ParentActiveSessionID = workerCreateRawString(metadata["parentActiveSessionId"])
		req.ParentSessionID = workerCreateRawString(metadata["parentSessionId"])
		req.SemanticSpawn = &SemanticSpawnOrigin{
			ParentSessionID:    req.ParentSessionID,
			SpawnedByRequestID: req.SpawnedByRequestID,
		}
	}
	return req, nil
}

func workerCreateRawString(raw json.RawMessage) *string {
	value, ok := rawJSONString(raw)
	if !ok {
		return nil
	}
	return &value
}

// HandleCreate opens or initializes the worker-owned transcript and installs the
// create-time identity before this worker accepts prompts.
func (w *Worker) HandleCreate(ctx context.Context, payload json.RawMessage) DaemonResponse {
	const command = "create"
	if w == nil {
		return responseFailure(nil, command, "Session core is unavailable", nil)
	}
	w.createMu.Lock()
	defer w.createMu.Unlock()
	loop, releaseLoop := w.acquireSessionLoop()
	defer releaseLoop()
	current := w.coreSnapshot()
	if current.ShutdownRequested {
		return responseFailure(nil, command, "Session is shutting down", nil)
	}
	if current.Created && current.storeSlot != nil {
		store := current.storeSnapshot()
		if store == nil {
			return responseFailure(nil, command, "Session store snapshot is not available", nil)
		}
		return responseSuccess(nil, command, map[string]any{"sessionId": store.SessionID, "activeSessionId": current.ActiveSessionID, "cwd": current.CWD, "sessionFile": store.Path})
	}
	request, err := PrepareCreateRequest(payload, w.Config.AgentDir)
	if err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var resources CreateSessionResources
	if err := json.Unmarshal(payload, &resources); err != nil {
		return responseFailure(nil, command, "Invalid create config: "+err.Error(), nil)
	}
	for _, key := range []string{"appendSystemPrompt", "skills", "promptTemplates"} {
		if raw, ok := fields[key]; ok {
			var items []*string
			if err := json.Unmarshal(raw, &items); err != nil || items == nil || slices.Contains(items, nil) {
				return responseFailure(nil, command, "Invalid create config: "+key+" must be an array of strings", nil)
			}
		}
	}
	var lease *SessionLease
	newID := ""
	leaseOwned := false
	defer func() {
		if lease != nil && !leaseOwned {
			lease.Release()
		}
	}()
	if !request.NoSession {
		path := ""
		if request.SessionPath != nil {
			path = *request.SessionPath
		} else {
			newID = newSessionID()
			path = filepath.Join(request.SessionDir, SessionFileName(newID))
		}
		lease, err = AcquireRuntimeSessionLease(path, w.Config.AgentDir)
		if err != nil {
			return createFailureResponse(err)
		}
	}
	if engine, ok := w.Engine.(*AgentSessionEngine); ok {
		selection := EngineModelSelection{Provider: workerCreateRawString(fields["provider"]), Model: workerCreateRawString(fields["model"]), APIKey: workerCreateRawString(fields["apiKey"]), Thinking: request.RequestedThinking}
		engine.ConfigureCreateModel(selection)
		engine.ConfigureCreateResources(resources)
		if resources.Autonomous != nil {
			engine.ConfigureAutonomousRuntime(resources.Autonomous, nil)
		}
	}
	if err := ctx.Err(); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	var store *SessionFile
	opened := false
	if request.SessionPath != nil && !request.NoSession {
		if info, err := os.Stat(*request.SessionPath); err == nil {
			if !info.Mode().IsRegular() {
				return responseFailure(nil, command, fmt.Sprintf("Saved session path is not a regular file: %s", *request.SessionPath), nil)
			}
			core.RepairSessionJSONLDamage(*request.SessionPath)
			store, err = OpenSessionFileWindowed(*request.SessionPath)
			if err != nil {
				return responseFailure(nil, command, err.Error(), nil)
			}
			opened = true
		} else if !os.IsNotExist(err) {
			return responseFailure(nil, command, err.Error(), nil)
		}
	}
	if store == nil {
		store = NewSessionFile(request.CWD, request.ParentSessionPath, valueOrZero(request.RLMDepth))
		if newID != "" {
			store.Header.ID = newID
		}
		if !request.NoSession {
			path := ""
			if request.SessionPath != nil {
				path = *request.SessionPath
			} else {
				path = filepath.Join(request.SessionDir, SessionFileName(store.SessionID()))
			}
			store.Path = path
			if err := store.Rewrite(); err != nil {
				return responseFailure(nil, command, err.Error(), nil)
			}
		}
	}
	store.publishStoreState()
	autoCompaction := true
	var restoredScopedModels json.RawMessage
	if opened {
		request.CWD = store.Header.CWD
		if info, ok := ReadSessionInfo(store.Path); ok {
			if info.Cwd != "" {
				request.CWD = info.Cwd
			}
			if info.AutoCompactionEnabled != nil {
				autoCompaction = *info.AutoCompactionEnabled
			}
			restoredScopedModels = info.ScopedModels
		}
	}
	effectiveDepth := request.RLMDepth
	if effectiveDepth == nil {
		effectiveDepth = store.RLMDepth()
	}
	childID := request.RLMChildID
	if childID == nil && store.Header.ParentSession != nil && store.Path != "" {
		parentDir := filepath.Base(filepath.Dir(store.Path))
		if strings.HasPrefix(parentDir, "sub-") {
			childID = &parentDir
		}
	}
	var interruptedCompactionRequested, interruptedCompactionPersisted bool
	var restoredTier *types.ServiceTier
	if opened {
		settings := store.RestoredSettings()
		if store.HasServiceTier() && len(settings.ServiceTier) != 0 {
			var tier *types.ServiceTier
			if json.Unmarshal(settings.ServiceTier, &tier) == nil {
				restoredTier = tier
			}
		}
	}
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(request.CWD, w.Config.AgentDir))
	configuredTier := effectiveCreateServiceTier(settings.GetDefaultServiceTier(), restoredTier, request.ServiceTier)
	patterns := createModelPatterns(fields, settings)
	scoped := []ScopedModel{}
	var restoredScopedRows []json.RawMessage
	if len(restoredScopedModels) > 0 {
		if err := json.Unmarshal(restoredScopedModels, &restoredScopedRows); err != nil {
			return responseFailure(nil, command, "Invalid saved scoped models: "+err.Error(), nil)
		}
	}
	if engine, ok := w.Engine.(*AgentSessionEngine); ok {
		if len(patterns) > 0 {
			engine.modelRegistryMu.RLock()
			registry := engine.modelRegistry
			engine.modelRegistryMu.RUnlock()
			if registry != nil {
				for _, item := range core.ResolveModelScopeFromModels(patterns, registry.GetAvailable()) {
					var level *types.ThinkingLevel
					if item.ThinkingLevel != nil {
						value := types.ThinkingLevel(*item.ThinkingLevel)
						level = &value
					}
					scoped = append(scoped, ScopedModel{Model: item.Model, ThinkingLevel: level})
				}
			}
		}
		if len(restoredScopedModels) > 0 {
			if err := json.Unmarshal(restoredScopedModels, &scoped); err != nil {
				return responseFailure(nil, command, "Invalid saved scoped models: "+err.Error(), nil)
			}
			patterns = nil
		}
		engine.ConfigureStartupScope(StartupScope{ScopedModels: scoped, Patterns: patterns, IsContinuing: opened})
		if !opened {
			if provider, model, ok := engine.CreationModel(); ok {
				store.AppendModelChange(provider, model)
			}
			store.AppendThinkingLevelChange(engine.EffectiveThinkingLevel())
		}
		if store.Path != "" {
			path := store.Path
			engine.SetSessionFile(&path)
			if opened {
				if err := engine.RestoreSessionModel(path); err != nil {
					return responseFailure(nil, command, err.Error(), nil)
				}
			}
			if opened && !store.HasThinkingLevel() {
				if _, err := store.PersistEntry("thinking_level_change", sessionEntryFields(map[string]string{"thinkingLevel": engine.EffectiveThinkingLevel()}), NowISO()); err != nil {
					return responseFailure(nil, command, err.Error(), nil)
				}
			}
		}
		activeTier := configuredTier
		if model, modelErr := engine.ResolveModel(); modelErr == nil && !types.SupportsServiceTier(&model, configuredTier) {
			activeTier = types.ServiceTierDefault
		}
		engine.ConfigureServiceTier(&activeTier)
		identity := RlmSessionIdentity{RLMDepth: valueOrZero(effectiveDepth), RLMMaxDepth: request.RLMMaxDepth, CWD: &request.CWD, SessionID: workerCreateStringPointer(store.SessionID()), Thinking: request.Thinking, ChildScript: request.ChildScript, SemanticSpawn: request.SemanticSpawn, FactoryChild: request.FactoryChild}
		if store.Path != "" {
			identity.SessionFile = &store.Path
		}
		if err := engine.ConfigureRLMIdentity(identity); err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
		w.installWorkerEngineWiring(engine)
		if model, err := engine.ResolveModel(); err == nil {
			go func() { _ = engine.EnsureCoreSessionAsync(context.Background(), model) }()
		}
	}
	if !store.HasServiceTier() || request.ServiceTier != nil {
		if _, err := store.PersistEntry("service_tier_change", sessionEntryFields(map[string]any{"serviceTier": configuredTier}), NowISO()); err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
	}
	if opened {
		if _, err := store.PersistEntry("session_state", sessionEntryFields(map[string]any{"state": map[string]string{"status": "active"}}), NowISO()); err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
	} else {
		store.AppendSessionState("active")
	}
	if request.Name != nil && strings.TrimSpace(*request.Name) != "" {
		name := strings.TrimSpace(*request.Name)
		if opened {
			if _, err := store.PersistEntry("session_info", sessionEntryFields(map[string]string{"name": name}), NowISO()); err != nil {
				return responseFailure(nil, command, err.Error(), nil)
			}
		} else {
			store.AppendSessionInfo(name)
		}
	}
	if !opened && store.Path != "" {
		if err := store.Rewrite(); err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
	}
	var suspended bool
	loadLegacy := func() ([]QueuedItem, []QueuedItem, error) {
		if !opened {
			return nil, nil, nil
		}
		w.recoveryMu.Lock()
		defer w.recoveryMu.Unlock()
		journal, err := w.recoveryJournalLocked()
		var steering, followUp []QueuedItem
		if err == nil && journal != nil {
			steering, followUp, suspended, err = restoreQueueSnapshot(journal, w.Config.ActiveSessionID)
		}
		if !w.recoveryJournalReady && journal != nil {
			closeErr := journal.Close()
			w.recoveryJournal = nil
			if err == nil {
				err = closeErr
			}
		}
		return steering, followUp, err
	}
	interruptedCompactionRequested, interruptedCompactionPersisted = persistInterruptedCompaction(store, fields["interruptedCompaction"])
	if engine, ok := w.Engine.(*AgentSessionEngine); ok && store.Path != "" {
		binding := SessionJobBinding{ActiveSessionID: w.Config.ActiveSessionID, SessionID: store.SessionID(), SessionFile: store.Path, Cwd: request.CWD}
		if err := bindCreateScheduledJobs(ctx, engine.config.CronStore, binding); err != nil {
			return responseFailure(nil, command, err.Error(), nil)
		}
	}
	mailbox, steering, followUp, err := openInputMailbox(store, loadLegacy, w.Config.AgentDir)
	if err != nil {
		return responseFailure(nil, command, "Could not open input mailbox: "+err.Error(), nil)
	}
	if mailbox != nil {
		w.recoveryMu.Lock()
		journal, journalErr := w.recoveryJournalLocked()
		if journalErr == nil && journal != nil {
			delete(journal.queueSnapshots, w.Config.ActiveSessionID)
			suspended = recoverQueueSuspension(journal, w.Config.ActiveSessionID, store.Header.ID, suspended)
			journalErr = journal.RecordQueueState(w.Config.ActiveSessionID, store.Header.ID, &store.Path, len(steering) != 0 || len(followUp) != 0, "queue_state_recovered", suspended)
			if journalErr == nil {
				steering, followUp, journalErr = recoverInFlightTurn(journal, w.Config.ActiveSessionID, store, mailbox, steering, followUp)
			}
		}
		if !w.recoveryJournalReady && journal != nil {
			closeErr := journal.Close()
			w.recoveryJournal = nil
			if journalErr == nil {
				journalErr = closeErr
			}
		}
		w.recoveryMu.Unlock()
		if journalErr != nil {
			mailbox.Close()
			return responseFailure(nil, command, "Could not recover interrupted turn: "+journalErr.Error(), nil)
		}
	}
	if engine, ok := w.Engine.(*AgentSessionEngine); ok {
		steering, followUp, err = restoreInboxMailbox(mailbox, engine, store, steering, followUp)
		if err != nil {
			mailbox.Close()
			return responseFailure(nil, command, "Could not restore input mailbox: "+err.Error(), nil)
		}
	}
	parked := parkedRowsFromMailbox(mailbox)
	w.recoveryMu.Lock()
	w.mailbox = mailbox
	w.recoveryMu.Unlock()
	steeringMode, followUpMode := settings.GetSteeringMode(), settings.GetFollowUpMode()
	forcedAllSteering := false
	for _, item := range steering {
		if item.ForcedBatch {
			forcedAllSteering = true
			break
		}
	}
	scopedRows := restoredScopedRows
	if len(restoredScopedModels) == 0 {
		scopedRows = make([]json.RawMessage, 0, len(scoped))
		for _, model := range scoped {
			if raw, e := json.Marshal(model); e == nil {
				scopedRows = append(scopedRows, raw)
			}
		}
	}
	tierText, activeTierText := string(configuredTier), string(configuredTier)
	if modelEngine, ok := w.Engine.(*AgentSessionEngine); ok {
		if model, modelErr := modelEngine.ResolveModel(); modelErr == nil && !types.SupportsServiceTier(&model, configuredTier) {
			activeTierText = string(types.ServiceTierDefault)
		}
	}
	activeMS, epoch := store.CompactionClockState()
	toolUseCount := store.ToolCallCount()
	err = loop.Do(context.Background(), func(core *SessionCore) error {
		if core == nil {
			return fmt.Errorf("Session core is unavailable")
		}
		if core.ShutdownRequested {
			return fmt.Errorf("Session is shutting down")
		}
		core.CWD, core.Store, core.Created = request.CWD, store, true
		core.setQueues(steering, followUp)
		core.PendingNextTurn = parked
		core.QueuedInputSuspended = suspended
		core.AutoCompactionEnabled = autoCompaction
		core.SteeringMode, core.FollowUpMode = string(steeringMode), string(followUpMode)
		core.ForcedAllSteering = forcedAllSteering
		core.ScopedModels = scopedRows
		core.ServiceTier, core.ActiveServiceTier = &tierText, &activeTierText
		core.RestoreCompactionClock(activeMS, epoch)
		core.RLMDepth = valueOrZero(effectiveDepth)
		core.ChildScript = cloneString(request.ChildScript)
		core.RLMChildID, core.ParentActiveSessionID, core.ParentSessionID = childID, request.ParentActiveSessionID, request.ParentSessionID
		if childID != nil {
			core.RuntimeKind = "subagent"
		}
		core.ToolUseCount = toolUseCount
		return nil
	})
	if err != nil {
		w.recoveryMu.Lock()
		if w.mailbox == mailbox {
			w.mailbox = nil
		}
		w.recoveryMu.Unlock()
		if closeErr := mailbox.Close(); closeErr != nil {
			err = fmt.Errorf("%v; close input mailbox: %w", err, closeErr)
		}
		return responseFailure(nil, command, err.Error(), nil)
	}
	if engine, ok := w.Engine.(interface{ SetAutoCompactionEnabled(bool) }); ok {
		engine.SetAutoCompactionEnabled(autoCompaction)
	}
	w.Engine.SetQueueModes(string(steeringMode), string(followUpMode))
	w.sessionLease = lease
	leaseOwned = true
	w.recoveryMu.Lock()
	if journal, err := w.recoveryJournalLocked(); err == nil && journal != nil {
		_ = journal.Record(w.Config.ActiveSessionID, store.SessionID(), optionalString(store.Path), true, "create")
		if !w.recoveryJournalReady {
			_ = journal.Close()
			w.recoveryJournal = nil
		}
	}
	w.recoveryMu.Unlock()
	w.refreshAgentMessageIdentity()
	w.SessionCreated(store.SessionID())
	w.rebindCreateHerdrReporter(fields, request, store)
	var engine *AgentSessionEngine
	if activeEngine, ok := w.Engine.(*AgentSessionEngine); ok {
		engine = activeEngine
	}
	select {
	case w.Work <- struct{}{}:
	default:
	}
	if engine != nil {
		if opened {
			reseedCreateRLMChildren(engine, store.Path)
		}
		engine.modelRegistryMu.RLock()
		registry := engine.modelRegistry
		engine.modelRegistryMu.RUnlock()
		sessionID := store.SessionID()
		var childRecords []ChildRecord
		if engine.children != nil {
			childRecords = engine.children.List()
		}
		snapshots := createContextTreeChildSnapshots(w.Config.AgentDir, childRecords)
		w.contextTree.PokeRefresh(context.Background(), &sessionID, store.Path, func(ctx context.Context, id, file string) (*CachedContextTreeWalk, error) {
			return walkContextTreeChildren(w.Config.AgentDir, id, snapshots, file, registry)
		})
	}
	w.wireCreateChildNotifiers()
	if opened {
		w.runnerMu.Lock()
		runCtx := w.runContext
		w.runnerMu.Unlock()
		if runCtx != nil {
			w.queueChildTurnNotice(runCtx, true)
		}
	}
	data := map[string]any{"sessionId": store.SessionID(), "activeSessionId": w.Config.ActiveSessionID, "sessionFile": optionalString(store.Path), "cwd": request.CWD, "rlmDepth": w.coreSnapshot().summary.rlmDepth}
	if interruptedCompactionRequested {
		data["interruptedCompactionPersisted"] = interruptedCompactionPersisted
	}
	return responseSuccess(nil, command, data)
}

func valueOrZero(value *uint32) uint32 {
	if value == nil {
		return 0
	}
	return *value
}
func workerCreateStringPointer(value string) *string { return &value }
func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func rebindCreateScheduledJobs(store ScheduledJobStore, binding SessionJobBinding, mutationHook func(core.RlmHeartbeatMutation) error) error {
	identity, ok := BindSessionJobArtifact(store, binding)
	if !ok {
		return nil
	}
	jobs, err := store.RebindSessionJobs(identity)
	if err != nil {
		return err
	}
	if mutationHook != nil {
		for _, job := range jobs {
			if err := mutationHook(core.RlmHeartbeatMutation{Job: job}); err != nil {
				return err
			}
		}
	}
	return nil
}

func bindCreateScheduledJobs(ctx context.Context, configured any, binding SessionJobBinding) error {
	switch jobs := configured.(type) {
	case *ScheduledJobs:
		_, err := jobs.BindSession(ctx, binding)
		return err
	case KernelCronWiring:
		if jobs.Scheduled != nil {
			_, err := jobs.Scheduled.BindSession(ctx, binding)
			return err
		}
		if store, ok := any(jobs.Store).(ScheduledJobStore); ok {
			return rebindCreateScheduledJobs(store, binding, jobs.MutationHook)
		}
	case *KernelCronWiring:
		if jobs != nil {
			if jobs.Scheduled != nil {
				_, err := jobs.Scheduled.BindSession(ctx, binding)
				return err
			}
			if store, ok := any(jobs.Store).(ScheduledJobStore); ok {
				return rebindCreateScheduledJobs(store, binding, jobs.MutationHook)
			}
		}
	case ScheduledJobStore:
		return rebindCreateScheduledJobs(jobs, binding, nil)
	}
	return nil
}
func persistInterruptedCompaction(store *SessionFile, raw json.RawMessage) (requested, persisted bool) {
	if len(raw) == 0 {
		return false, false
	}
	requested = true
	var record struct {
		Reason     string `json:"reason"`
		DeclaredAt string `json:"declaredAt"`
	}
	if json.Unmarshal(raw, &record) != nil {
		return requested, true
	}
	if record.Reason != "threshold" && record.Reason != "overflow" && record.Reason != "requested" {
		return requested, true
	}
	if record.DeclaredAt == "" {
		record.DeclaredAt = NowISO()
	}
	details, _ := json.Marshal(map[string]string{"reason": record.Reason, "outcome": string(CompactionCancelled)})
	fields := map[string]json.RawMessage{}
	fields["customType"] = json.RawMessage(`"compaction_outcome"`)
	fields["content"] = json.RawMessage(`"Compaction cancelled"`)
	fields["display"] = json.RawMessage(`true`)
	fields["details"] = details
	for _, entry := range store.LoadedEntries() {
		if entry.Type == "custom_message" && reflect.DeepEqual(entry.Fields, fields) {
			return requested, true
		}
	}
	_, err := store.PersistEntry("custom_message", fields, record.DeclaredAt)
	return requested, err == nil
}

func effectiveCreateServiceTier(configured types.ServiceTier, restored, requested *types.ServiceTier) types.ServiceTier {
	if requested != nil {
		return *requested
	}
	if restored != nil {
		return *restored
	}
	return configured
}

func reseedCreateRLMChildren(engine *AgentSessionEngine, parentFile string) {
	if engine.children == nil || engine.config.SupervisorLink == nil || parentFile == "" {
		return
	}
	link := engine.config.SupervisorLink
	configPath := filepath.Join(DescriptorDir(engine.config.AgentDir, link.SocketPath), SupervisorConfigFileName)
	supervisor := LoadSupervisorConfig(configPath, link.SocketPath)
	if supervisor == nil || supervisor.DefaultSessionDir == nil {
		return
	}
	ledger := NewRLMChildLedger(engine.config.AgentDir, *supervisor.DefaultSessionDir)
	edges, _, err := ledger.EdgesWithDeletedChildren()
	if err != nil {
		return
	}
	parent, err := filepath.Abs(parentFile)
	if err != nil {
		return
	}
	for _, edge := range edges {
		if edge.Deleted != nil {
			continue
		}
		edgeParent, parentErr := filepath.Abs(edge.Parent)
		if parentErr != nil || edgeParent != parent {
			continue
		}
		childFile := edge.Child
		sessionID := strings.TrimSuffix(filepath.Base(childFile), filepath.Ext(childFile))
		if sessionID == "" {
			continue
		}
		display := ReadRLMSubagentDisplay(filepath.Dir(childFile))
		if display != nil && display.ChildID != edge.ChildID {
			display = nil
		}
		verdict := RunVerdict{Kind: "done"}
		if display != nil && display.Status == "running" {
			verdict.Kind = "error"
		}
		state := ReseededRunState(verdict)
		child := ChildRecord{ChildID: edge.ChildID, ActiveSessionID: sessionID, SessionID: &sessionID, SessionFile: &childFile, SessionName: edge.Name, SessionDir: filepath.Dir(childFile), State: state}
		if display != nil {
			if display.Prompt != nil {
				child.Label = RLMChildLabel(*display.Prompt)
			}
			child.StartedAtMS = display.CreatedAt
			if len(display.Model) != 0 {
				var model struct {
					Provider string `json:"provider"`
					ModelID  string `json:"modelId"`
				}
				if json.Unmarshal(display.Model, &model) == nil && model.Provider != "" && model.ModelID != "" {
					child.Model = model.Provider + "/" + model.ModelID
				}
			}
		}
		if child.Label == "" {
			child.Label = RLMChildLabel("")
		}
		child.usage = &ChildUsageRecord{ChildID: child.ChildID, primePending: true}
		engine.children.Register(child)
	}
}

func createThinkingLevel(fields map[string]json.RawMessage) (*string, error) {
	raw, present := fields["thinking"]
	if !present {
		return nil, nil
	}
	level, ok := rawJSONString(raw)
	if !ok {
		return nil, fmt.Errorf("Invalid thinking level: expected a string")
	}
	if types.ThinkingLevelFromStr(level) == nil {
		return nil, fmt.Errorf("Invalid thinking level \"%s\". Valid values: off, minimal, low, medium, high, xhigh, max", level)
	}
	return &level, nil
}

func createModelPatterns(fields map[string]json.RawMessage, settings *core.SettingsManager) []string {
	if raw, ok := fields["models"]; ok {
		var values []json.RawMessage
		if json.Unmarshal(raw, &values) == nil && values != nil {
			patterns := make([]string, 0, len(values))
			for _, value := range values {
				if pattern, ok := rawJSONString(value); ok {
					patterns = append(patterns, pattern)
				}
			}
			return patterns
		}
	}
	if configured := settings.GetEnabledModels(); configured != nil {
		return append([]string(nil), (*configured)...)
	}
	return nil
}

func createContextTreeChildSnapshots(agentDir string, children []ChildRecord) []map[string]any {
	artifactsRoot := SessionArtifactsDir(agentDir)
	snapshots := make([]map[string]any, 0, len(children))
	for _, child := range children {
		dir := child.SessionDir
		if dir == "" && child.SessionFile != nil && *child.SessionFile != "" {
			dir = filepath.Dir(*child.SessionFile)
		}
		if dir == "" {
			dir = filepath.Join(artifactsRoot, child.ChildID)
		}
		status := child.State.Status()
		if status == "done" {
			status = "completed"
		}
		label := child.Label
		if label == "" {
			label = child.SessionName
		}
		duration := uint64(0)
		if now := NowMillis(); now > child.StartedAtMS {
			duration = now - child.StartedAtMS
		}
		row := map[string]any{"id": child.ChildID, "activeSessionId": child.ActiveSessionID, "sessionName": child.SessionName, "label": label, "status": status, "durationMs": duration, "sessionDir": dir}
		if child.Model != "" {
			row["model"] = child.Model
		}
		if child.AnswerPreview != nil {
			row["answerPreview"] = *child.AnswerPreview
		}
		if childError := child.State.Error(); childError != nil {
			row["error"] = *childError
		}
		snapshots = append(snapshots, row)
	}
	return snapshots
}

func (w *Worker) rebindCreateHerdrReporter(fields map[string]json.RawMessage, request CreateRequest, store *SessionFile) {
	var env map[string]string
	_ = json.Unmarshal(fields["env"], &env)
	filtered := FilterHerdrClientEnv(env)
	var reporter HerdrReporter
	spawnedAsChild := request.RLMDepth != nil && *request.RLMDepth > 0
	config, configured := HerdrConfigFromEnv(filtered)
	active := w.coreSnapshot().Busy
	if configured && !spawnedAsChild {
		generation := w.herdrGeneration.Add(1)
		ref := NewHerdrSessionRef(optionalString(store.Path), workerCreateStringPointer(store.SessionID()))
		reporter = StartHerdrReporter(config, ref, generation, &w.herdrGeneration)
	} else if !spawnedAsChild && w.herdr.Enabled() {
		return
	}
	ref := NewHerdrSessionRef(optionalString(store.Path), workerCreateStringPointer(store.SessionID()))
	reporter.SessionStarted(active, ref)
	w.herdr = reporter
}

func (w *Worker) wireCreateChildNotifiers() {
	engine, ok := w.Engine.(*AgentSessionEngine)
	if !ok || engine.children == nil {
		return
	}
	engine.children.SetDeleteNotifier(func(id string) {
		engine.NotifyChildStateChanged()
		if w.contextTree != nil {
			w.contextTree.InvalidateChild(id)
		}
	})
	engine.children.SetChildUpdateSink(func(child ChildRecord) {
		engine.NotifyChildStateChanged()
		status := child.State.Status()
		if status == "done" {
			status = "completed"
		}
		dir := child.SessionDir
		if dir == "" && child.SessionFile != nil {
			dir = filepath.Dir(*child.SessionFile)
		}
		if dir == "" {
			dir = filepath.Join(SessionArtifactsDir(w.Config.AgentDir), child.ChildID)
		}
		label := child.Label
		if label == "" {
			label = child.SessionName
		}
		duration := uint64(0)
		if now := NowMillis(); now > child.StartedAtMS {
			duration = now - child.StartedAtMS
		}
		row := map[string]any{"id": child.ChildID, "activeSessionId": child.ActiveSessionID, "sessionName": child.SessionName, "label": label, "status": status, "durationMs": duration, "sessionDir": dir}
		if child.Model != "" {
			row["model"] = child.Model
		}
		if child.AnswerPreview != nil {
			row["answerPreview"] = *child.AnswerPreview
		}
		if childError := child.State.Error(); childError != nil {
			row["error"] = *childError
		}
		parentID := cloneString(w.coreSnapshot().summary.rlmChildID)
		if parentID != nil {
			row["parentId"] = *parentID
		}
		frame, err := json.Marshal(map[string]any{"type": "rlm_child_update", "child": row})
		if err == nil {
			w.Events.Send(SessionEventFrame(frame))
		}
	})
}
