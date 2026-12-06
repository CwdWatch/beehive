package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/types"
)

const (
	RefinementAuditCustomType   = "beehive.refinement"
	RefinementOutcomeCustomType = "refinement_outcome"
	RefinementNoticeCustomType  = "refinement_notice"
	AutoRefineCompactReason     = "compact"
)

type CommittedRefinement struct {
	Result RefinementResult
	Rows   []types.CustomMessage
}

// RefinementStores tracks the same stores the harness digest and kernel use.
type RefinementStores struct {
	GlobalDir string
	LocalDir  *string
	Group     *GroupLookup
}

func (s *AgentSession) RefinementStores() (RefinementStores, error) {
	if s.HarnessDigest == nil {
		return RefinementStores{}, fmt.Errorf("refinement requires the session's harness digest context; this session was built without one")
	}
	context := s.HarnessDigest
	return RefinementStores{GlobalDir: context.GlobalDir, LocalDir: context.LocalDir, Group: context.Group}, nil
}

// AutoRefineGates controls automatic refinement admission.
type AutoRefineGates struct {
	Enabled      bool
	TurnInterval uint64
	Compact      bool
	CooldownMS   uint64
}

func DefaultAutoRefineGates() AutoRefineGates {
	return AutoRefineGates{Enabled: true, TurnInterval: 25, Compact: true, CooldownMS: 1200000}
}
func NewAutoRefineGates(enabled *bool, interval *uint64, compact *bool, cooldownMS *uint64) AutoRefineGates {
	g := DefaultAutoRefineGates()
	if enabled != nil {
		g.Enabled = *enabled
	}
	if interval != nil {
		g.TurnInterval = *interval
		if g.TurnInterval < 1 {
			g.TurnInterval = 1
		}
	}
	if compact != nil {
		g.Compact = *compact
	}
	if cooldownMS != nil {
		g.CooldownMS = *cooldownMS
	}
	return g
}

// RefinementSource identifies the trigger that initiated a refinement.
type RefinementSource uint8

const (
	RefinementAuto RefinementSource = iota
	RefinementUser
	RefinementSelf
)

func (s RefinementSource) String() string {
	switch s {
	case RefinementAuto:
		return "auto"
	case RefinementUser:
		return "user"
	case RefinementSelf:
		return "self"
	}
	return ""
}

// AutoRefineInstructions adds reviewer guidance to an approved automatic run.
func AutoRefineInstructions(reason string, review AutoRefineReview) string {
	detail := ""
	if review.Instructions != nil {
		detail = "\n\nReviewer instructions: " + *review.Instructions
	}
	return fmt.Sprintf("Automatic refine review triggered by %s. Only create/update/delete local harness entries if there is clear evidence that should help this session continue. Prefer an empty edits array over speculative or one-off memories. Do not promote anything global unless explicitly requested. Reviewer rationale: %s%s", reason, review.Rationale, detail)
}

// CreateRefinementOutcomeMessage builds the user-visible result row.
func CreateRefinementOutcomeMessage(result RefinementResult) types.CustomMessage {
	details := map[string]any{
		"refinementId": result.ID,
		"summary":      result.Summary,
		"scope":        resultScope(result.Scope),
		"edits":        result.AppliedEdits,
	}
	if result.RollbackOf != nil {
		details["rollbackOf"] = *result.RollbackOf
	}
	encoded, _ := json.Marshal(details)
	return types.CustomMessage{
		CustomType: RefinementOutcomeCustomType,
		Content:    types.UserContent{Text: "Refinement complete: " + result.Summary},
		Display:    true,
		Details:    encoded,
		Timestamp:  NowMillis(),
		Rest:       types.NewOrderedObject(),
	}
}

// CreateRefinementNoticeMessage builds the model-facing, non-display row.
func CreateRefinementNoticeMessage(result RefinementResult, source RefinementSource) types.CustomMessage {
	details := map[string]any{
		"refinementId": result.ID,
		"summary":      result.Summary,
		"scope":        resultScope(result.Scope),
		"edits":        result.AppliedEdits,
		"source":       source.String(),
	}
	if result.RollbackOf != nil {
		details["rollbackOf"] = *result.RollbackOf
	}
	encoded, _ := json.Marshal(details)
	return types.CustomMessage{
		CustomType: RefinementNoticeCustomType,
		Content:    types.UserContent{Text: fmt.Sprintf("[%s-refinement]\n\n%s", source.String(), FormatRefinementNoticeBody(result))},
		Display:    false,
		Details:    encoded,
		Timestamp:  NowMillis(),
		Rest:       types.NewOrderedObject(),
	}
}

func resultScope(scope *HarnessScope) HarnessScope {
	if scope != nil {
		return *scope
	}
	return HarnessScopeLocal
}

// ContextRowsByIDs selects persisted refinement rows in transcript order.
func ContextRowsByIDs(entries []FileEntry, ids []string) []types.CustomMessage {
	wanted := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		wanted[id] = struct{}{}
	}
	rows := make([]types.CustomMessage, 0, len(ids))
	for _, entry := range entries {
		if entry.Type != "custom_message" {
			continue
		}
		if _, ok := wanted[entry.ID]; !ok {
			continue
		}
		data, err := json.Marshal(entry.Fields.Values)
		if err != nil {
			continue
		}
		var row types.CustomMessage
		if json.Unmarshal(data, &row) != nil {
			continue
		}
		row.Timestamp = TimestampToMillis(entry.Timestamp)
		rows = append(rows, row)
	}
	return rows
}

// SessionRefinerCall routes refinement calls through the same fallback headers as the session model.
func SessionRefinerCall(auxiliary *AuxiliaryModelContext, model types.Model, apiKey *string, sessionID string) (RefinerFn, error) {
	return SessionRefinerCallWithContext(context.Background(), auxiliary, model, apiKey, sessionID)
}

// SessionRefinerCallWithContext routes a cancellable refinement call with the session model's fallback headers.
func SessionRefinerCallWithContext(ctx context.Context, auxiliary *AuxiliaryModelContext, model types.Model, apiKey *string, sessionID string) (RefinerFn, error) {
	if auxiliary == nil {
		return defaultRefinerCallWithContext(ctx, apiKey, nil, sessionID), nil
	}
	routed := SessionFallbackWithHeaders(*auxiliary, model, apiKey)
	return defaultRefinerCallWithContext(ctx, routed.APIKey, routed.Headers, sessionID), nil
}

// RecordedRefinerCall persists billed usage after the provider returns a completed reply.
func RecordedRefinerCall(call RefinerFn, source string, session *SessionManager, usageStore RlmChildUsageStore) RefinerFn {
	return func(model types.Model, systemPrompt, prompt string) (types.AssistantMessage, error) {
		reply, err := call(model, systemPrompt, prompt)
		if err != nil {
			return types.AssistantMessage{}, err
		}
		if usageStore != nil {
			usage := NewModelUsage(source, reply.Provider, reply.Model, ModelTokenUsage{
				InputTokens: reply.Usage.Input, OutputTokens: reply.Usage.Output,
				CacheRead: reply.Usage.CacheRead, CacheWrite: reply.Usage.CacheWrite,
				TotalTokens: reply.Usage.TotalTokens, Cost: reply.Usage.Cost,
			})
			if usage != nil {
				sessionID := ""
				if session != nil {
					sessionID = session.GetSessionID()
				}
				if err := usageStore.AppendModelUsage(context.Background(), sessionID, *usage); err != nil {
					log.Printf("bh-core: model usage row not persisted: %v", err)
				}
			}
		}
		return reply, nil
	}
}

// DefaultRefinerCall builds a one-shot SSE completion request that reuses the session ID.
func DefaultRefinerCall(apiKey *string, headers map[string]string, sessionID string) RefinerFn {
	return defaultRefinerCallWithContext(context.Background(), apiKey, headers, sessionID)
}

func defaultRefinerCallWithContext(ctx context.Context, apiKey *string, headers map[string]string, sessionID string) RefinerFn {
	return func(model types.Model, systemPrompt, prompt string) (types.AssistantMessage, error) {
		requestContext := types.Context{
			SystemPrompt: &systemPrompt,
			Messages: []types.Message{{Role: "user", User: &types.UserMessage{
				Content: types.UserContent{Text: prompt}, Rest: types.NewOrderedObject(),
			}}},
		}
		transport := types.TransportSse
		options := ai.SimpleStreamOptions{
			Base:      ai.StreamOptions{APIKey: apiKey, Headers: headers, SessionID: &sessionID, Transport: &transport, Signal: ctx},
			Reasoning: types.MinimumReasoning(&model),
		}
		reply, err := ai.CompleteSimple(&model, &requestContext, &options)
		if err != nil {
			return types.AssistantMessage{}, err
		}
		return *reply, nil
	}
}

type refinementInputs struct {
	transcript RefineTranscriptParts
	state      HarnessState
	history    []RefinementResult
	group      *SessionGroup
}

func loadRefinementInputs(session *SessionManager, stores RefinementStores, scope HarnessScope) (refinementInputs, error) {
	transcript, err := session.RefineTranscriptParts()
	if err != nil {
		return refinementInputs{}, err
	}
	globalState := LoadHarnessState(stores.GlobalDir, HarnessScopeGlobal)
	var group *SessionGroup
	var groupState *HarnessState
	if stores.Group != nil {
		if resolved, ok := stores.Group.Resolve(); ok {
			group = &resolved
			state := LoadHarnessState(resolved.Dir, HarnessScopeGroup)
			groupState = &state
		}
	}
	var localState *HarnessState
	if stores.LocalDir != nil {
		state := LoadHarnessState(*stores.LocalDir, HarnessScopeLocal)
		localState = &state
	}
	var state HarnessState
	switch scope {
	case HarnessScopeGlobal:
		state = MergeHarnessStates(&globalState, nil, nil)
	case HarnessScopeGroup:
		state = MergeHarnessStates(&globalState, groupState, nil)
	case HarnessScopeLocal:
		state = MergeHarnessStates(&globalState, groupState, localState)
	default:
		return refinementInputs{}, fmt.Errorf("unknown harness refinement scope %q", scope)
	}
	history := LoadGlobalRefinementHistory(stores.GlobalDir)
	if group != nil {
		history = append(history, LoadGlobalRefinementHistory(group.Dir)...)
	}
	history = MergeRefinementHistory(history, transcript.RefinementHistory)
	return refinementInputs{transcript: transcript, state: state, history: history, group: group}, nil
}

func localStoreDir(localDir *string) (string, error) {
	if localDir == nil {
		return "", fmt.Errorf("Local harness refinement requires a persisted session; use global refinement instead.")
	}
	return *localDir, nil
}

func stripDisplayPrefixes(plan RefinementPlan) RefinementPlan {
	for i := range plan.Proposal.Edits {
		id := plan.Proposal.Edits[i].ID
		for _, prefix := range []string{"local:", "group:", "global:"} {
			if strings.HasPrefix(id, prefix) {
				plan.Proposal.Edits[i].ID = strings.TrimPrefix(id, prefix)
				break
			}
		}
	}
	return plan
}

func refinementStoreDir(scope HarnessScope, stores RefinementStores, group *SessionGroup) (string, error) {
	switch scope {
	case HarnessScopeGlobal:
		return stores.GlobalDir, nil
	case HarnessScopeGroup:
		if group == nil {
			return "", fmt.Errorf("This session has no group, so there is no group harness store.")
		}
		return group.Dir, nil
	case HarnessScopeLocal:
		return localStoreDir(stores.LocalDir)
	default:
		return "", fmt.Errorf("unknown harness refinement scope %q", scope)
	}
}

// RunRefinement plans against the requested harness scope and commits the result with its transcript rows.
func RunRefinement(session *SessionManager, loop *agent.Agent, compactionFlight *sync.Mutex, inFlight *atomic.Uint64, cancel agent.AbortSignal, agentDir *string, options RefineOptions, source RefinementSource, model types.Model, refineCall RefinerFn, stores RefinementStores) (CommittedRefinement, error) {
	if inFlight != nil {
		inFlight.Add(1)
		defer inFlight.Add(^uint64(0))
	}
	if session == nil || loop == nil {
		return CommittedRefinement{}, fmt.Errorf("refinement requires an active session and agent")
	}
	if cancel.IsAborted() {
		return CommittedRefinement{}, agent.AbortedErrorValue()
	}
	var settings *SettingsManager
	if agentDir != nil {
		settings = CreateSettingsManager(session.CWD(), *agentDir)
	}
	if !RefinementEnabled(settings) {
		return CommittedRefinement{}, fmt.Errorf("Harness refinements are disabled in /settings")
	}
	if options.Global && options.Group {
		return CommittedRefinement{}, fmt.Errorf("a refinement targets one scope: group and global are exclusive")
	}
	requestedScope := options.RequestedScope()
	if options.Group && (stores.Group == nil) {
		return CommittedRefinement{}, fmt.Errorf("Group harness refinement requires a session group; set one in the agents view, or use local or global refinement.")
	}
	if options.Group {
		if _, ok := stores.Group.Resolve(); !ok {
			return CommittedRefinement{}, fmt.Errorf("Group harness refinement requires a session group; set one in the agents view, or use local or global refinement.")
		}
	}
	if options.RollbackID == nil && requestedScope == HarnessScopeLocal {
		if _, err := localStoreDir(stores.LocalDir); err != nil {
			return CommittedRefinement{}, err
		}
	}
	inputs, err := loadRefinementInputs(session, stores, requestedScope)
	if err != nil {
		return CommittedRefinement{}, err
	}
	if inputs.group != nil {
		name := inputs.group.Name
		options.GroupName = &name
	}
	baselineScope := requestedScope
	if options.RollbackID != nil {
		for i := range inputs.history {
			if inputs.history[i].ID == *options.RollbackID {
				if scope := InferRefinementResultScope(inputs.history[i]); scope != nil {
					baselineScope = *scope
				}
				break
			}
		}
	}
	baselineDir, err := refinementStoreDir(baselineScope, stores, inputs.group)
	if err != nil {
		return CommittedRefinement{}, err
	}
	baselineState := LoadHarnessState(baselineDir, baselineScope)
	plan, err := PlanRefinement(inputs.transcript.Messages, &inputs.state, inputs.history, model, options, refineCall)
	if err != nil {
		return CommittedRefinement{}, err
	}
	plan = stripDisplayPrefixes(plan)
	targetScope := requestedScope
	if plan.RollbackScope != nil {
		targetScope = *plan.RollbackScope
	}
	targetDir, err := refinementStoreDir(targetScope, stores, inputs.group)
	if err != nil {
		return CommittedRefinement{}, err
	}
	if options.RollbackID != nil {
		for _, result := range inputs.history {
			if result.ID != *options.RollbackID || result.HarnessStatePath == "" {
				continue
			}
			canonicalPath := func(path string) string {
				resolved := resolvedStateFile(path)
				absolute, err := filepath.Abs(resolved)
				if err != nil {
					return filepath.Clean(resolved)
				}
				if canonical, err := filepath.EvalSymlinks(absolute); err == nil {
					return filepath.Clean(canonical)
				}
				return filepath.Clean(absolute)
			}
			current := canonicalPath(GetHarnessStatePath(targetDir))
			recorded := canonicalPath(result.HarnessStatePath)
			if current != recorded {
				return CommittedRefinement{}, fmt.Errorf("Refinement %s was recorded against the harness store %s, not this session's current store %s; the rollback is refused rather than edit a store the refinement never touched", *options.RollbackID, result.HarnessStatePath, GetHarnessStatePath(targetDir))
			}
			break
		}
	}
	releaseIdle, err := loop.ReserveIdle(cancel.Context())
	if err != nil {
		return CommittedRefinement{}, err
	}
	defer releaseIdle()
	if compactionFlight != nil {
		compactionFlight.Lock()
		defer compactionFlight.Unlock()
	}
	if cancel.IsAborted() {
		return CommittedRefinement{}, agent.AbortedErrorValue()
	}
	factoryEnabled := agentDir != nil && FactoryEnabled(*agentDir)
	result, statePath, err := TryUpdateHarnessState(targetDir, targetScope, func(state *HarnessState) (RefinementResult, error) {
		if cancel.IsAborted() {
			return RefinementResult{}, agent.AbortedErrorValue()
		}
		if !RefinementEnabled(settings) {
			return RefinementResult{}, fmt.Errorf("Harness refinements were disabled during planning; the result was discarded")
		}
		return ApplyRefinementPlan(state, plan, options, &baselineState, factoryEnabled), nil
	})
	if err != nil {
		return CommittedRefinement{}, err
	}
	result.HarnessStatePath = statePath
	var historyErr error
	if targetScope == HarnessScopeGlobal || targetScope == HarnessScopeGroup {
		historyErr = AppendGlobalRefinement(targetDir, result)
	}
	resultJSON, err := json.Marshal(result)
	if err != nil {
		return CommittedRefinement{}, err
	}
	_, auditErr := session.AppendCustomEntryRetained(RefinementAuditCustomType, resultJSON)
	outcome := CreateRefinementOutcomeMessage(result)
	outcomeID, outcomeErr := session.AppendCustomMessageRetained(outcome.CustomType, outcome.Content, outcome.Display, outcome.Details)
	contextRowIDs := []string{outcomeID}
	var noticeErr error
	for _, edit := range result.AppliedEdits {
		if !edit.Applied {
			continue
		}
		notice := CreateRefinementNoticeMessage(result, source)
		noticeID, err := session.AppendCustomMessageRetained(notice.CustomType, notice.Content, notice.Display, notice.Details)
		noticeErr = err
		contextRowIDs = append(contextRowIDs, noticeID)
		break
	}
	rows := ContextRowsByIDs(session.RetainedEntries(), contextRowIDs)
	loopRows := make([]agent.AgentMessage, 0, len(rows))
	for _, row := range rows {
		if message, ok := SessionMessageToLoop(SessionAgentMessage{Custom: row}); ok {
			loopRows = append(loopRows, message)
		}
	}
	loop.AppendMessages(loopRows)
	committed := CommittedRefinement{Result: result, Rows: rows}
	var failures []string
	if historyErr != nil {
		failures = append(failures, "shared history: "+historyErr.Error())
	}
	if auditErr != nil {
		failures = append(failures, "audit: "+auditErr.Error())
	}
	if outcomeErr != nil {
		failures = append(failures, "outcome: "+outcomeErr.Error())
	}
	if noticeErr != nil {
		failures = append(failures, "notice: "+noticeErr.Error())
	}
	if len(failures) != 0 {
		return committed, fmt.Errorf("refinement applied but records were not persisted: %s", strings.Join(failures, "; "))
	}
	return committed, nil
}

// ReviewCompactAutoRefine decides whether a compacted conversation merits an automatic refinement.
func (s *AgentSession) ReviewCompactAutoRefine(ctx context.Context, model *types.Model, apiKey *string, turnsSinceLastReview uint32, branchVersion uint64) (*AutoRefineReview, error) {
	if s == nil || model == nil || !s.AutoRefineAllowedValue() {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stores, err := s.RefinementStores()
	if err != nil {
		return nil, err
	}
	if s.Session == nil {
		return nil, fmt.Errorf("session is unavailable")
	}
	inputs, err := loadRefinementInputs(s.Session, stores, HarnessScopeLocal)
	if err != nil {
		return nil, err
	}
	call, err := SessionRefinerCallWithContext(ctx, s.AuxiliaryModel, *model, apiKey, s.Session.GetSessionID())
	if err != nil {
		return nil, err
	}
	call = RecordedRefinerCall(call, "refine_review", s.Session, s.UsageStore)
	review, err := ReviewAutoRefine(inputs.transcript.Messages, &inputs.state, inputs.history, *model, AutoRefineReviewContext{
		Reason: AutoRefineCompactReason, TurnsSinceLastReview: turnsSinceLastReview,
	}, call)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !review.ShouldRefine || !s.CompactAutoRefineBranchVersionUnchanged(branchVersion) {
		return nil, nil
	}
	return &review, nil
}

// RunApprovedRefine applies the auto-refine review's instructions as a normal refinement run.
func (s *AgentSession) RunApprovedRefine(ctx context.Context, review *AutoRefineReview, model *types.Model, apiKey *string, cancel agent.AbortSignal) (*RefinementResult, error) {
	if review == nil || model == nil {
		return nil, fmt.Errorf("approved refinement review and model are required")
	}
	if cancel.IsAborted() {
		return nil, agent.AbortedErrorValue()
	}
	instructions := AutoRefineInstructions(AutoRefineCompactReason, *review)
	results := s.startRefinement(RefineOptions{Instructions: &instructions}, RefinementAuto, *model, apiKey)
	select {
	case result, ok := <-results:
		if !ok {
			return nil, fmt.Errorf("refinement task ended without a result")
		}
		if result.Err != nil {
			return nil, result.Err
		}
		return &result.Value.Result, nil
	case <-ctx.Done():
		s.CancelRefinement()
		return nil, ctx.Err()
	case <-cancel.Aborted():
		return nil, agent.AbortedErrorValue()
	}
}

// CancelRefinement aborts the active refinement signal, if one was installed.
func (s *AgentSession) CancelRefinement() {
	if s != nil && s.RefinementCancel != nil {
		s.RefinementCancel.Abort()
	}
}
