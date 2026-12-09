package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
	"github.com/google/uuid"
)

var _ core.RlmSubagentHost = (*SupervisorChildSessions)(nil)

const (
	rlmHostStateTimeout = 5 * time.Second
	rlmHostKillTimeout  = 30 * time.Second
)

// CreateSessionLaunchEnv builds the minimal depth-0 child environment and carries
// the provider key and telemetry switches that affect the parent's process.
func createSessionLaunchEnv(model string, readEnv func(string) (string, bool), providerEnvKey func(string) string) map[string]string {
	env := map[string]string{}
	for _, key := range append([]string{"PATH"}, core.TelemetrySwitchVars[:]...) {
		if value, ok := readEnv(key); ok {
			env[key] = value
		}
	}
	provider := model
	if before, _, ok := strings.Cut(model, "/"); ok {
		provider = before
	}
	key := providerEnvKey(provider)
	if key != "" {
		if value, ok := readEnv(key); ok {
			env[key] = value
		}
	}
	return env
}

func (s *SupervisorChildSessions) noteModelAllowlistRefusal(surface string, err error, cwd string) {
	var refusal core.ModelAllowlistRefusal
	if !errors.As(err, &refusal) {
		return
	}
	sink := s.ModelRefusalTelemetry()
	if telemetry, ok := sink.(*ModelRefusalTelemetry); ok {
		telemetry.noteRefused(surface, refusal.Selector, cwd)
		return
	}
	provider, modelID, _ := strings.Cut(refusal.Selector, "/")
	core.TrackModelRefused(sink, surface, provider, modelID)
}

// ResolveThinking applies explicit model policy before the requested override and
// inherits the parent's setting only when neither provides a value.
type rlmChildPolicy struct {
	Registry           *core.ModelRegistry
	Allowlist          DaemonAllowlist
	ConfiguredThinking *core.ThinkingLevelSetting
}

func workerModelRegistry(agentDir string) *core.ModelRegistry {
	return core.NewFileModelRegistry(core.NewFileAuthStorage(agentDir, nil), filepath.Join(agentDir, "models.json"))
}

func (s *SupervisorChildSessions) childPolicy(identity ParentIdentity) (rlmChildPolicy, error) {
	registry := workerModelRegistry(s.AgentDir())
	allowlist, configuredThinking, err := PolicyFor(valueOr(identity.CWD, "/"), s.AgentDir(), identity.SessionFile, identity.RLMDepth, false)
	if err != nil {
		return rlmChildPolicy{}, err
	}
	return rlmChildPolicy{
		Registry:           registry,
		Allowlist:          allowlist,
		ConfiguredThinking: configuredThinking,
	}, nil
}

func configuredChildThinking(identity ParentIdentity) (*core.ThinkingLevelSetting, error) {
	if identity.SessionFile == nil || *identity.SessionFile == "" {
		if identity.RLMDepth == 0 {
			return nil, nil
		}
		return nil, errors.New("sub-agent policy cannot be read without the child's session log")
	}

	var workflowEffort *core.ThinkingLevelSetting
	rootSessionFile, err := core.VisitSessionAncestors(*identity.SessionFile, identity.RLMDepth, func(log string, _ uint32) error {
		workflow, err := core.WorkflowPolicy(log)
		if err != nil {
			return err
		}
		if workflow == nil {
			return nil
		}
		if workflow.OperatorWorkflow != nil {
			grant, err := core.LoadWorkflowOverride(*workflow.OperatorWorkflow)
			if err != nil {
				return err
			}
			var allowedModels []string
			if grant.Subagents != nil {
				allowedModels = grant.Subagents.AllowedModels
			}
			if grant.Model != workflow.RunnerModel || (allowedModels == nil) != (workflow.AllowedModels == nil) || !slices.Equal(allowedModels, workflow.AllowedModels) {
				return fmt.Errorf("operator workflow %q model grant no longer matches this run", *workflow.OperatorWorkflow)
			}
		}
		if workflow.Effort != nil {
			if workflowEffort != nil && *workflowEffort != *workflow.Effort {
				return errors.New("conflicting nested workflow effort constraints")
			}
			workflowEffort = workflow.Effort
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	policy, err := core.LoadSessionSubagentPolicy(rootSessionFile)
	if err != nil {
		return nil, err
	}
	if workflowEffort != nil && policy.Effort != nil && *workflowEffort != *policy.Effort {
		return nil, errors.New("workflow effort conflicts with the session's child effort policy")
	}
	if workflowEffort != nil {
		return workflowEffort, nil
	}
	return policy.Effort, nil
}

// ResolveThinking applies configured child policy before the requested override
// and inherits the parent's setting only when neither provides a value.
func resolveThinking(configured *core.ThinkingLevelSetting, requested, inherited *string) (*string, error) {
	if configured != nil {
		selected := string(*configured)
		return &selected, nil
	}
	if requested != nil {
		return requested, nil
	}
	return inherited, nil
}

// ModelDiscoveryCatalog returns the authenticated catalog filtered by this
// parent's effective child model policy.
func (s *SupervisorChildSessions) ModelDiscoveryCatalog() ([]core.RlmModelInfo, bool, error) {
	policy, err := s.childPolicy(s.Identity())
	if err != nil {
		return nil, true, err
	}
	models, err := DiscoverableModels(policy.Registry, policy.Allowlist)
	if err != nil {
		return nil, true, err
	}
	return models, true, nil
}

// Spawn admits a named child, records it before replying, and launches the first
// parent-message prompt after the current parent turn has completed.
func (s *SupervisorChildSessions) Spawn(request core.RlmSpawnRequest) (core.RlmSpawnHandle, error) {
	identity := s.Identity()
	if identity.SessionFile == nil || *identity.SessionFile == "" {
		return core.RlmSpawnHandle{}, errors.New("rlm.spawn requires a saved parent session to record the child")
	}
	if err := s.checkDepthLimit(identity); err != nil {
		return core.RlmSpawnHandle{}, err
	}
	childID := "sub-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	name := core.CreateDefaultRlmSubagentSessionName(request.Prompt, childID)
	if request.Name != nil {
		name = *request.Name
	}
	if request.Name != nil && !s.ReserveSpawnName(name) {
		return core.RlmSpawnHandle{}, core.SpawnNameUnavailableError(name, identity.RLMDepth+1)
	}
	if request.Name != nil {
		defer s.ReleaseSpawnName(name)
	}
	depth := identity.RLMDepth + 1
	for _, existing := range s.ChildSnapshots() {
		if existing.SessionName == name {
			return core.RlmSpawnHandle{}, core.SpawnNameUnavailableError(name, depth)
		}
	}
	for _, peer := range s.childRosterRows() {
		if peerString(peer, "relationship") == "child" && peerString(peer, "sessionName") == name {
			return core.RlmSpawnHandle{}, core.SpawnNameUnavailableError(name, depth)
		}
	}
	policy, err := s.childPolicy(identity)
	if err != nil {
		return core.RlmSpawnHandle{}, err
	}
	model, err := ResolveChildModel(policy.Registry, request.Model, identity.Model, "subagent", policy.Allowlist)
	if err != nil {
		s.noteModelAllowlistRefusal("spawn", err, valueOr(identity.CWD, "/"))
		return core.RlmSpawnHandle{}, err
	}
	thinking, err := resolveThinking(policy.ConfiguredThinking, request.Thinking, identity.Thinking)
	if err != nil {
		return core.RlmSpawnHandle{}, err
	}
	if err := AssertThinkingSupported(policy.Registry, thinking, model); err != nil {
		return core.RlmSpawnHandle{}, err
	}
	cwd, err := ResolveChildCWD(valueOr(identity.CWD, "/"), valueOr(request.CWD, ""), "rlm.spawn")
	if err != nil {
		return core.RlmSpawnHandle{}, err
	}
	dir, err := s.ChildSessionDir(childID)
	if err != nil {
		return core.RlmSpawnHandle{}, err
	}
	metadata := map[string]any{"kind": "subagent", "rlmChildId": childID, "parentActiveSessionId": s.parentActiveSessionID, "rlmDepth": identity.RLMDepth + 1, "createdAt": uint64(time.Now().UnixMilli())}
	if request.Factory != nil {
		metadata["factory"] = request.Factory
	}
	created, err := s.createChild(context.Background(), childID, &name, &request.Prompt, identity.RLMDepth+1, model, thinking, cwd, dir, nil, request.SpawnedByRequestID, metadata, identity, types.CollectProcessLaunchEnv())
	if err != nil {
		return core.RlmSpawnHandle{}, err
	}
	label := strings.Join(strings.Fields(request.Prompt), " ")
	if label == "" {
		label = "child agent"
	}
	if runes := []rune(label); len(runes) > 200 {
		label = strings.TrimRightFunc(string(runes[:197]), unicode.IsSpace) + "..."
	}
	record := ChildRecord{ChildID: childID, ActiveSessionID: created.activeSessionID, SessionID: created.sessionID, SessionFile: created.sessionFile, SessionName: valueOr(created.sessionName, name), SessionDir: created.sessionDir, Model: model, Label: label, StartedAtMS: uint64(time.Now().UnixMilli()), State: RunningRunState()}
	s.Register(record)
	turn := s.ParentTurnSnapshot()
	prompt := "[task from parent]\n\n" + request.Prompt
	from := map[string]any{"activeSessionId": s.parentActiveSessionID}
	if identity.SessionID != nil {
		from["sessionId"] = *identity.SessionID
	}
	if name := s.ParentSessionName(); name != nil {
		from["sessionName"] = *name
	}
	fromData, err := json.Marshal(from)
	if err != nil {
		return core.RlmSpawnHandle{}, err
	}
	relationship := core.AgentFamilyParent
	row, err := core.CreateAgentSessionMessageRow(core.AgentSessionMessageRowPayload{ID: "spawn:" + childID, Prompt: prompt, Message: request.Prompt, From: fromData, FromRelationship: &relationship, Timestamp: uint64(time.Now().UnixMilli())})
	if err != nil {
		s.Remove(childID)
		return core.RlmSpawnHandle{}, err
	}
	rowData, err := json.Marshal(row)
	if err != nil {
		_ = s.killChild(context.Background(), created.activeSessionID, ChildCloseKilled)
		if !s.settleFailed(childID, err.Error()) {
			go s.watchChildSettle(context.Background(), childID)
		}
		return core.RlmSpawnHandle{}, err
	}
	go func() {
		if turn.running {
			s.WaitParentTurn(turn.completed, 24*time.Hour)
		}
		if rec := s.Find(childID); rec == nil || rec.Retirement.ClosedByParent() {
			return
		}
		rowArgument := stringPointer(string(rowData))
		if err := s.promptChild(context.Background(), created.activeSessionID, prompt, rowArgument); err != nil && !sessionFileCarriesSpawnKickoff(created.sessionFile, "spawn:"+childID) {
			if retryErr := s.promptChild(context.Background(), created.activeSessionID, prompt, rowArgument); retryErr != nil {
				_ = s.killChild(context.Background(), created.activeSessionID, ChildCloseKilled)
				if !s.settleFailed(childID, fmt.Sprintf("%v; retry failed: %v", err, retryErr)) {
					go s.watchChildSettle(context.Background(), childID)
				}
				return
			}
		}
		if rec := s.Find(childID); rec != nil {
			rec.promptAdmitted = true
		}
		s.watchChildSettle(context.Background(), childID)
	}()
	return core.RlmSpawnHandle{RlmChildID: childID, Name: name, SessionDir: created.sessionDir, Model: model}, nil
}

// CreateSession launches a depth-0 root session using only the documented
// process environment values inherited from the parent worker.
func (s *SupervisorChildSessions) CreateSession(request core.RlmCreateSessionRequest) (core.RlmCreateSessionHandle, error) {
	identity := s.Identity()
	if identity.RLMDepth != 0 {
		return core.RlmCreateSessionHandle{}, errors.New("rlm.create_session is available only from a depth-0 session")
	}
	policy, err := s.childPolicy(identity)
	if err != nil {
		return core.RlmCreateSessionHandle{}, err
	}
	model, err := ResolveChildModel(policy.Registry, request.Model, identity.Model, "top-level session", policy.Allowlist)
	if err != nil {
		s.noteModelAllowlistRefusal("create_session", err, valueOr(identity.CWD, "/"))
		return core.RlmCreateSessionHandle{}, err
	}
	thinking, err := resolveThinking(policy.ConfiguredThinking, request.Thinking, identity.Thinking)
	if err != nil {
		return core.RlmCreateSessionHandle{}, err
	}
	if err := AssertThinkingSupported(policy.Registry, thinking, model); err != nil {
		return core.RlmCreateSessionHandle{}, err
	}
	cwd, err := ResolveChildCWD(valueOr(identity.CWD, "/"), valueOr(request.CWD, ""), "rlm.create_session")
	if err != nil {
		return core.RlmCreateSessionHandle{}, err
	}
	sessionsDir := filepath.Join(s.agentDir, "sessions")
	if err := os.MkdirAll(sessionsDir, 0700); err != nil {
		return core.RlmCreateSessionHandle{}, fmt.Errorf("create sessions dir %s: %w", sessionsDir, err)
	}
	created, err := s.launchChild(context.Background(), "root", valueOr(request.Name, "root"), request.Prompt, 0, model, thinking, cwd, sessionsDir, nil, identity, createSessionLaunchEnv(model, func(key string) (string, bool) { value, ok := os.LookupEnv(key); return value, ok }, func(provider string) string {
		keys := ai.FindEnvKeys(provider)
		if len(keys) == 0 {
			return ""
		}
		return keys[0]
	}))
	if err != nil {
		return core.RlmCreateSessionHandle{}, err
	}
	if created.summaryRLMDepth != nil && *created.summaryRLMDepth != 0 {
		return core.RlmCreateSessionHandle{}, errors.New("Daemon supervisor returned an invalid depth-0 session summary")
	}
	return core.RlmCreateSessionHandle{ActiveSessionID: created.activeSessionID, SessionID: valueOr(created.sessionID, created.activeSessionID), Name: valueOr(created.sessionName, created.activeSessionID), SessionFile: valueOr(created.sessionFile, ""), Model: model}, nil
}

func (s *SupervisorChildSessions) ListSubagents() ([]core.RlmSubagentEntry, error) {
	records := s.ChildSnapshots()
	order := s.BeginObservation()
	var peers []map[string]any
	if len(records) > 0 {
		peers = s.childRosterRows()
	}
	if peers != nil {
		for _, record := range records {
			var live map[string]any
			for _, peer := range peers {
				if peerString(peer, "rlmChildId") == record.ChildID {
					live = peer
					break
				}
			}
			if live == nil {
				for _, peer := range peers {
					if peerString(peer, "activeSessionId") == record.ActiveSessionID {
						live = peer
						break
					}
				}
			}
			current := s.Find(record.ChildID)
			if current == nil {
				continue
			}
			if live == nil {
				current.followUpRunning = false
				continue
			}
			current.followUpRunning = childFollowUpEligible(current) && live["isStreaming"] == true
			s.ObserveLiveState(current.ChildID, live, order, childObservationRoster)
		}
	}
	records = s.ChildSnapshots()
	out := make([]core.RlmSubagentEntry, 0, len(records))
	for _, record := range records {
		out = append(out, record.Entry(uint64(time.Now().UnixMilli())))
	}
	return out, nil
}

func (s *SupervisorChildSessions) childRosterRows() []map[string]any {
	result, err := s.Command(map[string]any{"type": "list_agent_peers", "workerToken": s.workerToken}, 5*time.Second)
	if err != nil {
		return nil
	}
	payload, ok := result.(map[string]any)
	if !ok {
		return nil
	}
	peers, ok := payload["peers"].([]any)
	if !ok {
		return nil
	}
	rows := make([]map[string]any, 0, len(peers))
	for _, value := range peers {
		if row, ok := value.(map[string]any); ok {
			rows = append(rows, row)
		}
	}
	return rows
}

// AnyChildBusy reports whether a direct child is mid-turn. A child whose first run settled keeps
// working on the parent's later messages, and the parent's goal must wait for it.
func (s *SupervisorChildSessions) AnyChildBusy() bool {
	records := s.ChildSnapshots()
	if len(records) == 0 {
		return false
	}
	return childrenBusy(records, s.childRosterRows())
}

func childrenBusy(records []ChildRecord, peers []map[string]any) bool {
	ids := make(map[string]bool, 2*len(records))
	for _, record := range records {
		ids[record.ChildID] = true
		ids[record.ActiveSessionID] = true
	}
	for _, peer := range peers {
		if peer["isStreaming"] == true && (ids[peerString(peer, "rlmChildId")] || ids[peerString(peer, "activeSessionId")]) {
			return true
		}
	}
	return false
}

func peerString(peer map[string]any, key string) string {
	value, _ := peer[key].(string)
	return value
}

func (s *SupervisorChildSessions) DeleteSubagent(target string) (core.RlmDeleteSubagentResult, error) {
	if !s.replayRetiredUsage(target) {
		return core.RlmDeleteSubagentResult{}, errors.New("RLM child usage remains owed after retirement; retry deletion")
	}
	record, err := s.resolveChild(target, "subagent")
	if err != nil {
		deleted, found, deletedErr := s.resolveDeletedChild(target, "subagent")
		if deletedErr != nil {
			return core.RlmDeleteSubagentResult{}, deletedErr
		}
		if !found {
			return core.RlmDeleteSubagentResult{}, err
		}
		nowMS := uint64(time.Now().UnixMilli())
		duration := elapsedMS(nowMS, deleted.startedAtMS)
		activeSessionID := deleted.activeSessionID
		startedAt := deleted.startedAtMS
		entry := core.RlmSubagentEntry{RlmChildID: string(deleted.rlmChildID), ActiveSessionID: &activeSessionID, SessionID: deleted.sessionID, SessionName: deleted.sessionName, SessionDir: deleted.sessionDir, Status: rosterStatus(deleted.status), DurationMS: &duration, AnswerPreview: deleted.answerPreview, LastActivityAt: &startedAt}
		return core.RlmDeleteSubagentResult{Subagent: entry, Outcome: stringPointer("deleted")}, nil
	}
	if record.renameLock != nil {
		record.renameLock.Lock()
		defer record.renameLock.Unlock()
	}
	if s.Find(record.ChildID) != record || !childRecordMatches(record, target) {
		return core.RlmDeleteSubagentResult{}, fmt.Errorf("No direct RLM subagent matches %q in the current parent session", target)
	}
	_, alreadyTerminated := record.Retirement.Intent()
	if (record.Retirement.ClosedByParent() || record.Retirement.Retiring()) && !alreadyTerminated {
		return core.RlmDeleteSubagentResult{}, fmt.Errorf("No direct RLM subagent matches %q in the current parent session", target)
	}
	if !alreadyTerminated {
		s.refreshRecord(context.Background(), record.ChildID)
	}
	if s.Find(record.ChildID) != record {
		return core.RlmDeleteSubagentResult{}, fmt.Errorf("No direct RLM subagent matches %q in the current parent session", target)
	}
	wasRunning := record.State.IsRunning()
	activeSessionID := record.ActiveSessionID
	if wasRunning && !alreadyTerminated {
		entry := record.Entry(uint64(time.Now().UnixMilli()))
		return core.RlmDeleteSubagentResult{Subagent: entry, Outcome: stringPointer("running")}, nil
	}
	if !alreadyTerminated {
		s.emitChildUsage(record, false)
		payload, err := json.Marshal(map[string]any{"activeSessionId": activeSessionID, "rlmLedgerDelete": "user", "rlmChildId": record.ChildID})
		if err != nil {
			return core.RlmDeleteSubagentResult{}, err
		}
		if _, err := s.Command(DaemonCommand{Type: "kill", Payload: payload}, rlmHostKillTimeout); err != nil {
			return core.RlmDeleteSubagentResult{}, fmt.Errorf("kill RLM child %q: %w", target, err)
		}
		record.Retirement.Apply(RetirementEvent{Kind: "kill_confirmed", Intent: RetirementIntent{Kind: "delete", WasRunning: wasRunning}})
		s.retainRetiredUsage(record)
		s.emitChildUsage(record, true)
	}
	usagePersisted := s.forgetChildUsage(record)
	entry := record.Entry(uint64(time.Now().UnixMilli()))
	if !usagePersisted {
		s.retainRetiredUsage(record)
	}
	s.finishRetirement(record)
	if !usagePersisted {
		return core.RlmDeleteSubagentResult{}, errors.New("RLM child usage remains owed after retirement; retry deletion")
	}
	return core.RlmDeleteSubagentResult{Subagent: entry, Outcome: stringPointer("deleted")}, nil
}
func (s *SupervisorChildSessions) retainRetiredUsage(record *ChildRecord) {
	if record == nil || record.usage == nil {
		return
	}
	s.retiredUsageMu.Lock()
	defer s.retiredUsageMu.Unlock()
	for _, existing := range s.retiredUsage {
		if existing.ChildID == record.ChildID {
			return
		}
	}
	s.retiredUsage = append(s.retiredUsage, record)
}

func childRecordMatches(record *ChildRecord, target string) bool {
	return record != nil && (record.ChildID == target || record.ActiveSessionID == target || record.SessionID != nil && *record.SessionID == target || record.SessionName == target)
}

func (s *SupervisorChildSessions) resolveChild(target, missKind string) (*ChildRecord, error) {
	var match *ChildRecord
	for _, row := range s.ChildSnapshots() {
		if !childRecordMatches(&row, target) {
			continue
		}
		if match != nil {
			return nil, fmt.Errorf("RLM %s selector %q is ambiguous in the current parent session", missKind, target)
		}
		match = s.Find(row.ChildID)
	}
	if match == nil {
		return nil, fmt.Errorf("No direct RLM %s matches %q in the current parent session", missKind, target)
	}
	return match, nil
}

func (s *SupervisorChildSessions) resolveDeletedChild(target, missKind string) (deletedChild, bool, error) {
	s.deletedChildrenMu.Lock()
	defer s.deletedChildrenMu.Unlock()
	var match deletedChild
	found := false
	for _, row := range s.deletedChildren {
		if !deletedChildMatches(row, target) {
			continue
		}
		if found {
			return deletedChild{}, false, fmt.Errorf("RLM %s selector %q is ambiguous in the current parent session", missKind, target)
		}
		match, found = row, true
	}
	return match, found, nil
}

func deletedChildMatches(row deletedChild, target string) bool {
	return string(row.rlmChildID) == target || row.activeSessionID == target || row.sessionID != nil && *row.sessionID == target || row.sessionName == target
}

func (s *SupervisorChildSessions) Collect(targets []string, timeoutMS uint64) ([]core.RlmChildResult, error) {
	type selectedChild struct {
		record  *ChildRecord
		deleted *deletedChild
	}
	selected := make([]selectedChild, 0)
	if len(targets) == 0 {
		for _, record := range s.ChildSnapshots() {
			copy := record
			selected = append(selected, selectedChild{record: &copy})
		}
	} else {
		for _, target := range targets {
			record, err := s.resolveChild(target, "child")
			if err == nil {
				selected = append(selected, selectedChild{record: record})
				continue
			}
			deleted, found, deletedErr := s.resolveDeletedChild(target, "child")
			if deletedErr != nil {
				return nil, deletedErr
			}
			if !found {
				return nil, err
			}
			selectedCopy := deleted
			selected = append(selected, selectedChild{deleted: &selectedCopy})
		}
	}
	deadline := time.Now().Add(time.Duration(timeoutMS) * time.Millisecond)
	out := make([]core.RlmChildResult, 0, len(selected))
	for _, child := range selected {
		if child.deleted != nil {
			out = append(out, child.deleted.CollectResult(uint64(time.Now().UnixMilli())))
			continue
		}
		s.mu.RLock()
		record := *child.record
		s.mu.RUnlock()
		if !record.State.FunnelFired() && timeoutMS > 0 {
			remaining := time.Until(deadline)
			if remaining > 0 {
				s.waitForChild(context.Background(), record.ActiveSessionID, remaining)
			}
		}
		busy := s.refreshRecord(context.Background(), record.ChildID)
		if live := s.Find(record.ChildID); live != nil {
			if busy && !live.State.IsRunning() {
				s.armUsageWatch(live)
			}
			s.mu.RLock()
			record = *live
			s.mu.RUnlock()
		}
		out = append(out, record.CollectResult(uint64(time.Now().UnixMilli())))
	}
	return out, nil
}

func (s *SupervisorChildSessions) Rename(name string, sessionID *string) (string, error) {
	identity := s.Identity()
	selfTarget := sessionID == nil || *sessionID == s.parentActiveSessionID || identity.SessionID != nil && *sessionID == *identity.SessionID
	activeSessionID := s.parentActiveSessionID
	var child *ChildRecord
	if !selfTarget {
		idMatches := make([]*ChildRecord, 0, 1)
		nameMatch := false
		for _, row := range s.ChildSnapshots() {
			if row.ChildID == *sessionID || row.ActiveSessionID == *sessionID || row.SessionID != nil && *row.SessionID == *sessionID {
				if record := s.Find(row.ChildID); record != nil {
					idMatches = append(idMatches, record)
				}
			}
			if row.SessionName == *sessionID {
				nameMatch = true
			}
		}
		if len(idMatches) > 1 {
			return "", fmt.Errorf("rlm.rename session_id %q is ambiguous in the current parent session", *sessionID)
		}
		if len(idMatches) == 0 {
			if nameMatch {
				return "", fmt.Errorf("rlm.rename session_id %q must be the full session id or a child handle, not a session name or id suffix", *sessionID)
			}
			return "", errors.New("rlm.rename can only rename the current session or one of its direct children")
		}
		child = idMatches[0]
		activeSessionID = child.ActiveSessionID
		if child.renameLock != nil {
			child.renameLock.Lock()
			defer child.renameLock.Unlock()
		}
		if child.Retirement.ClosedByParent() {
			return "", errors.New("rlm.rename can only rename the current session or one of its direct children")
		}
	}
	payload := map[string]any{"activeSessionId": activeSessionID, "name": name}
	if child != nil {
		payload["renamedBy"] = core.AgentFamilyParent.String()
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	_, err = s.Command(DaemonCommand{Type: "rename", Payload: raw}, 30*time.Second)
	if err != nil && child != nil && child.SessionID != nil && strings.Contains(strings.ToLower(err.Error()), "unknown active session") {
		payload["activeSessionId"] = child.DurableSelector()
		raw, marshalErr := json.Marshal(payload)
		if marshalErr != nil {
			return "", marshalErr
		}
		_, err = s.Command(DaemonCommand{Type: "rename", Payload: raw}, 30*time.Second)
	}
	if err != nil {
		return "", err
	}
	if child != nil {
		child.SessionName = name
	}
	return name, nil
}

func (s *SupervisorChildSessions) SessionMessages(start int64, limit uint64, roles []string) (json.RawMessage, error) {
	if roles == nil {
		roles = []string{}
	}
	result, err := s.Command(map[string]any{"type": "get_session_messages", "activeSessionId": s.parentActiveSessionID, "start": start, "limit": limit, "roles": roles}, rlmChildStateTimeout)
	if err != nil {
		return nil, err
	}
	if reply, ok := result.(map[string]any); ok {
		RedactProviderBlockDetails(reply)
	}
	return json.Marshal(result)
}

func valueOr(p *string, fallback string) string {
	if p == nil {
		return fallback
	}
	return *p
}
func stringPointer(v string) *string { return &v }

func sessionFileCarriesSpawnKickoff(path *string, spawnRowID string) bool {
	if path == nil || *path == "" {
		return false
	}
	content, err := os.ReadFile(*path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(content), "\n") {
		var row struct {
			Type       string `json:"type"`
			CustomType string `json:"customType"`
			Details    struct {
				ID string `json:"id"`
			} `json:"details"`
		}
		if json.Unmarshal([]byte(line), &row) == nil && row.Type == "custom_message" && row.CustomType == core.AgentMessageCustomType && row.Details.ID == spawnRowID {
			return true
		}
	}
	return false
}

// checkDepthLimit enforces the root session's depth limit, read from disk at admission time; the
// parent's own depth comes from its session header. Neither depends on how the worker was launched.
func (s *SupervisorChildSessions) checkDepthLimit(identity ParentIdentity) error {
	cwd := ""
	if identity.CWD != nil {
		cwd = *identity.CWD
	}
	limit, _ := core.EffectiveRlmMaxDepth(*identity.SessionFile, cwd, s.AgentDir())
	depth := uint64(identity.RLMDepth)
	if info, ok := ReadSessionInfo(*identity.SessionFile); ok && uint64(info.RLMDepth) > depth {
		depth = uint64(info.RLMDepth)
	}
	if depth >= limit {
		return core.RlmDepthLimitError(uint32(depth), uint32(min(limit, uint64(^uint32(0)))))
	}
	return nil
}
