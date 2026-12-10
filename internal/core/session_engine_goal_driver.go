package core

import (
	"encoding/json"
	"fmt"
	agent "github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
	"github.com/google/uuid"
	"sync/atomic"
	"time"
)

type GoalBranchReload uint8

const (
	GoalBranchReloadSameTimeline GoalBranchReload = iota
	GoalBranchReloadFaithfulBranch
)

type UsageOutcome uint8

const (
	UsageOutcomeAccounted UsageOutcome = iota
	UsageOutcomeBudgetReached
	UsageOutcomeIgnored
)

type GoalDriver struct {
	published                  atomic.Pointer[types.GoalState]
	state                      types.GoalState
	accountedMessages          map[string]struct{}
	owedContinuationForRLMWork bool
	pendingContinuation        atomic.Bool
	noProgressStreak           uint32
	noProgressBackoffUntilMS   uint64
	parkedRefusalUntilMS       uint64
	countedNoProgressTurnMS    *int64
	billedTokens               atomic.Uint64
}

func NewGoalDriver() *GoalDriver {
	d := &GoalDriver{state: types.EmptyGoalState(), accountedMessages: map[string]struct{}{}}
	d.publishState()
	return d
}

func cloneGoalState(s types.GoalState) types.GoalState {
	cloneString := func(p *string) *string {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	cloneUint64 := func(p *uint64) *uint64 {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	s.GoalID = cloneString(s.GoalID)
	s.Objective = cloneString(s.Objective)
	s.TokenBudget = cloneUint64(s.TokenBudget)
	s.CreatedAt = cloneUint64(s.CreatedAt)
	s.UpdatedAt = cloneUint64(s.UpdatedAt)
	s.LastReason = cloneString(s.LastReason)
	s.LastError = cloneString(s.LastError)
	if s.NoProgressStreak != nil {
		v := *s.NoProgressStreak
		s.NoProgressStreak = &v
	}
	if s.NoProgressTurnMs != nil {
		v := *s.NoProgressTurnMs
		s.NoProgressTurnMs = &v
	}
	return s
}

func (d *GoalDriver) publishState() {
	state := cloneGoalState(d.state)
	d.published.Store(&state)
}

// PublishedState returns an independent snapshot without acquiring the goal lock.
func (d *GoalDriver) PublishedState() types.GoalState {
	if d == nil {
		return types.EmptyGoalState()
	}
	state := d.published.Load()
	if state == nil {
		return types.EmptyGoalState()
	}
	copy := cloneGoalState(*state)
	if copy.CreatedAt != nil {
		copy.TimeUsedSeconds = CreationElapsedSeconds(copy.CreatedAt, uint64(time.Now().UnixMilli()))
	}
	return copy
}
func (d *GoalDriver) State() *types.GoalState { return &d.state }
func (d *GoalDriver) StateWithCreationElapsed() types.GoalState {
	s := d.state
	if s.CreatedAt != nil {
		s.TimeUsedSeconds = CreationElapsedSeconds(s.CreatedAt, uint64(time.Now().UnixMilli()))
	}
	return s
}
func CreationElapsedSeconds(createdAt *uint64, now uint64) uint64 {
	if createdAt == nil || now < *createdAt {
		return 0
	}
	return (now - *createdAt) / 1000
}
func LatestPersistedGoalState(session *SessionManager) types.GoalState {
	if session == nil {
		return types.EmptyGoalState()
	}
	state := session.ActiveGoalState()
	if state == nil {
		return types.EmptyGoalState()
	}
	return *state
}
func LoadPersistedGoalDriver(session *SessionManager) *GoalDriver {
	s := LatestPersistedGoalState(session)
	if s.Status == types.GoalStatusActive {
		if e := session.StaleActiveGoalFailure(); e != nil {
			s.LastReason = e
			s.LastError = e
		}
	}
	return RestorePersistedGoalDriver(s)
}
func RestorePersistedGoalDriver(s types.GoalState) *GoalDriver {
	d := NewGoalDriver()
	d.RestoreFromPersisted(s)
	return d
}
func (d *GoalDriver) RestoreFromPersisted(s types.GoalState) {
	defer d.publishState()
	d.state = NormalizeGoalState(s)
	d.noProgressStreak = 0
	if d.state.NoProgressStreak != nil {
		d.noProgressStreak = *d.state.NoProgressStreak
	}
	d.noProgressBackoffUntilMS = 0
	d.parkedRefusalUntilMS = 0
	d.countedNoProgressTurnMS = d.state.NoProgressTurnMs
	d.ContinuationConsumed()
}
func (d *GoalDriver) ReloadFromBranch(session *SessionManager, rule GoalBranchReload) {
	defer d.publishState()
	prev := d.state
	next := NormalizeGoalState(LatestPersistedGoalState(session))
	if rule == GoalBranchReloadSameTimeline && next.GoalID != nil && prev.GoalID != nil && *next.GoalID == *prev.GoalID {
		if next.TokensUsed < prev.TokensUsed {
			next.TokensUsed = prev.TokensUsed
		}
		if next.ContinuationsUsed < prev.ContinuationsUsed {
			next.ContinuationsUsed = prev.ContinuationsUsed
		}
		if next.TimeUsedSeconds < prev.TimeUsedSeconds {
			next.TimeUsedSeconds = prev.TimeUsedSeconds
		}
		d.state = prev
		d.state.TokensUsed = next.TokensUsed
		d.state.ContinuationsUsed = next.ContinuationsUsed
		d.state.TimeUsedSeconds = next.TimeUsedSeconds
		return
	}
	d.ContinuationConsumed()
	d.billedTokens.Store(0)
	d.owedContinuationForRLMWork = false
	d.noProgressStreak = 0
	if next.NoProgressStreak != nil {
		d.noProgressStreak = *next.NoProgressStreak
	}
	d.noProgressBackoffUntilMS = 0
	d.parkedRefusalUntilMS = 0
	d.countedNoProgressTurnMS = next.NoProgressTurnMs
	if next.Status == types.GoalStatusActive {
		if e := session.StaleActiveGoalFailure(); e != nil {
			next.LastReason = e
			next.LastError = e
		}
	}
	d.state = next
}
func (d *GoalDriver) SetState(session *SessionManager, next types.GoalState) error {
	now := uint64(time.Now().UnixMilli())
	next.UpdatedAt = &now
	next = NormalizeGoalState(next)
	if next.CreatedAt != nil {
		next.TimeUsedSeconds = CreationElapsedSeconds(next.CreatedAt, now)
	}
	b, e := json.Marshal(next)
	if e != nil {
		return e
	}
	if _, e = session.AppendCustomEntry(GoalStateCustomType, b); e != nil {
		return e
	}
	if e = session.FlushNow(); e != nil {
		return e
	}
	if next.Status != types.GoalStatusActive {
		d.ContinuationConsumed()
	}
	d.state = next
	d.publishState()
	return nil
}
func (d *GoalDriver) Start(session *SessionManager, objectiveText string, tokenBudget *uint64) (types.GoalState, error) {
	objective, e := ValidateGoalObjective(objectiveText)
	if e != nil {
		return types.GoalState{}, e
	}
	budget, e := ValidateGoalBudget(tokenBudget)
	if e != nil {
		return types.GoalState{}, e
	}
	now := uint64(time.Now().UnixMilli())
	id := uuid.NewString()
	zero := uint32(0)
	goal := types.GoalState{Active: true, Status: types.GoalStatusActive, GoalID: &id, Objective: &objective, TokenBudget: budget, CreatedAt: &now, UpdatedAt: &now, NoProgressStreak: &zero}
	if e = d.SetState(session, goal); e != nil {
		return types.GoalState{}, e
	}
	d.accountedMessages = map[string]struct{}{}
	d.noProgressStreak = 0
	d.noProgressBackoffUntilMS = 0
	d.parkedRefusalUntilMS = 0
	d.countedNoProgressTurnMS = nil
	d.owedContinuationForRLMWork = false
	d.ContinuationConsumed()
	d.billedTokens.Store(0)
	return d.StateWithCreationElapsed(), nil
}
func (d *GoalDriver) Clear(session *SessionManager) error {
	if e := d.SetState(session, types.EmptyGoalState()); e != nil {
		return e
	}
	d.owedContinuationForRLMWork = false
	d.ContinuationConsumed()
	return nil
}
func (d *GoalDriver) BilledRowRecorder() func(*types.Usage) {
	return func(u *types.Usage) { d.billedTokens.Add(GoalTokenDeltaForUsage(int64(u.Input), int64(u.Output))) }
}
func (d *GoalDriver) RecordAssistantUsage(session *SessionManager, messageID string, usage types.Usage) (UsageOutcome, error) {
	if d.state.Status != types.GoalStatusActive {
		d.billedTokens.Store(0)
		return UsageOutcomeIgnored, nil
	}
	if _, ok := d.accountedMessages[messageID]; ok {
		return UsageOutcomeIgnored, nil
	}
	billed := d.billedTokens.Swap(0)
	delta := GoalTokenDeltaForUsage(int64(usage.Input), int64(usage.Output)) + billed
	next := d.state
	next.TokensUsed += delta
	reached := next.TokenBudget != nil && next.TokensUsed >= *next.TokenBudget
	if reached {
		next.Active = false
		next.Status = types.GoalStatusBudgetLimited
		reason := fmt.Sprintf("Reached %d token goal budget", *next.TokenBudget)
		next.LastReason = &reason
		next.LastError = nil
	}
	if e := d.SetState(session, next); e != nil {
		d.billedTokens.Add(billed)
		return UsageOutcomeIgnored, e
	}
	d.accountedMessages[messageID] = struct{}{}
	if reached {
		return UsageOutcomeBudgetReached, nil
	}
	return UsageOutcomeAccounted, nil
}
func (d *GoalDriver) Pause(session *SessionManager, reason string) error {
	if d.state.Status != types.GoalStatusActive {
		return nil
	}
	billed := d.billedTokens.Swap(0)
	next := d.state
	next.Active = false
	next.Status = types.GoalStatusPaused
	next.TokensUsed += billed
	next.LastReason = &reason
	next.LastError = nil
	if e := d.SetState(session, next); e != nil {
		d.billedTokens.Add(billed)
		return e
	}
	d.owedContinuationForRLMWork = false
	d.ContinuationConsumed()
	return nil
}
func (d *GoalDriver) ContinuationConsumed()     { d.pendingContinuation.Store(false) }
func (d *GoalDriver) PendingContinuation() bool { return d.pendingContinuation.Load() }
func (d *GoalDriver) MarkContinuationOwed() {
	if !d.PendingContinuation() {
		d.owedContinuationForRLMWork = true
	}
}
func (d *GoalDriver) OwesContinuation() bool { return d.owedContinuationForRLMWork }
func (d *GoalDriver) OwnsContinuationWakeup() bool {
	return d.state.Status == types.GoalStatusActive && d.state.Objective != nil
}

func (d *GoalDriver) Resume(session *SessionManager) (*types.CustomMessage, error) {
	if d.state.Objective == nil || (d.state.Status != types.GoalStatusPaused && d.state.Status != types.GoalStatusBudgetLimited && d.state.Status != types.GoalStatusError) {
		return nil, nil
	}
	exhausted := d.state.TokenBudget != nil && d.state.TokensUsed >= *d.state.TokenBudget
	next := d.state
	next.Active = !exhausted
	next.Status = types.GoalStatusActive
	if exhausted {
		next.Status = types.GoalStatusBudgetLimited
		next.Active = false
		reason := "Goal token budget already reached"
		next.LastReason = &reason
	} else {
		next.LastReason = nil
	}
	next.LastError = nil
	resumingError := d.state.Status == types.GoalStatusError
	if resumingError {
		z := uint32(0)
		next.NoProgressStreak = &z
		next.NoProgressTurnMs = nil
	}
	if e := d.SetState(session, next); e != nil {
		return nil, e
	}
	if resumingError {
		d.noProgressStreak = 0
		d.countedNoProgressTurnMS = nil
		d.noProgressBackoffUntilMS = 0
		d.parkedRefusalUntilMS = 0
	}
	if exhausted {
		return nil, nil
	}
	d.billedTokens.Store(0)
	m := GoalContextMessage(d.state, GoalContextContinuation)
	return &m, nil
}
func (d *GoalDriver) validateUpdate(objectiveText *string, tokenBudget *uint64) (*string, *uint64, error) {
	if d.state.Objective == nil || d.state.Status == types.GoalStatusIdle || d.state.Status == types.GoalStatusComplete {
		return nil, nil, fmt.Errorf("cannot update goal because this thread has no open goal")
	}
	if objectiveText == nil && tokenBudget == nil {
		return nil, nil, fmt.Errorf("goal update needs an objective or a token_budget")
	}
	objective := d.state.Objective
	if objectiveText != nil {
		v, err := ValidateGoalObjective(*objectiveText)
		if err != nil {
			return nil, nil, err
		}
		objective = &v
	}
	budget, err := ValidateGoalBudget(tokenBudget)
	if err != nil {
		return nil, nil, err
	}
	if budget == nil {
		budget = d.state.TokenBudget
	}
	return objective, budget, nil
}

func (d *GoalDriver) Update(session *SessionManager, objectiveText *string, tokenBudget *uint64) (*types.CustomMessage, error) {
	objective, budget, e := d.validateUpdate(objectiveText, tokenBudget)
	if e != nil {
		return nil, e
	}
	exhausted := budget != nil && d.state.TokensUsed >= *budget
	limited := d.state.Status == types.GoalStatusActive && exhausted
	next := d.state
	next.Objective = objective
	next.TokenBudget = budget
	if limited {
		next.Active = false
		next.Status = types.GoalStatusBudgetLimited
		reason := "Goal token budget already reached"
		next.LastReason = &reason
	}
	if e = d.SetState(session, next); e != nil {
		return nil, e
	}
	m := GoalContextMessage(d.state, GoalContextObjectiveUpdated)
	return &m, nil
}
func (d *GoalDriver) Complete(session *SessionManager) error {
	if d.state.Objective == nil || d.state.Status == types.GoalStatusIdle {
		return nil
	}
	next := d.state
	next.Active = false
	next.Status = types.GoalStatusComplete
	reason := "Goal achieved"
	next.LastReason = &reason
	next.LastError = nil
	return d.SetState(session, next)
}
func (d *GoalDriver) FinishForTerminalMessage(session *SessionManager, stopReason agent.StopReason, errorMessage, providerFailureKind *string) error {
	if stopReason != agent.StopReasonError {
		return nil
	}
	return d.RecordFailedTurn(session, errorMessage, providerFailureKind)
}
func (d *GoalDriver) RecordFailedTurn(session *SessionManager, errorMessage, providerFailureKind *string) error {
	if d.state.Status != types.GoalStatusActive {
		return nil
	}
	retryAlreadyArmed := d.noProgressBackoffUntilMS > uint64(time.Now().UnixMilli()) && d.state.LastError != nil
	reason := "Assistant response failed"
	if errorMessage != nil && *errorMessage != "" {
		reason = *errorMessage
	}
	next := d.state
	next.LastReason = &reason
	next.LastError = &reason
	if e := d.SetState(session, next); e != nil {
		return e
	}
	safetyBlock := (providerFailureKind != nil && (*providerFailureKind == "refusal" || *providerFailureKind == "safety")) ||
		ClassifyErrorMessage(reason).Subtype == "refusal"
	if safetyBlock {
		d.noProgressBackoffUntilMS = 0
	} else if !retryAlreadyArmed {
		d.noProgressBackoffUntilMS = uint64(time.Now().UnixMilli() + 300000)
	}
	return nil
}
func GoalContextMessage(s types.GoalState, kind GoalContextKind) types.CustomMessage {
	b, _ := json.Marshal(GoalContextDetails{Kind: kind, GoalID: s.GoalID, Objective: valueOrEmpty(s.Objective), Status: s.Status, ContinuationsUsed: s.ContinuationsUsed})
	return types.CustomMessage{CustomType: GoalContextCustomType, Content: types.UserContent{Text: "[goal: " + GoalContextLabel(kind) + "]\n\n" + GoalContextPrompt(s, kind)}, Display: true, Details: b, Timestamp: uint64(time.Now().UnixMilli())}
}
func valueOrEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
func (d *GoalDriver) NextContinuationMessage(session *SessionManager, lastTurn *agent.AssistantMessage, activity TurnActivity) (*types.CustomMessage, error) {
	if d.state.Status != types.GoalStatusActive || d.state.Objective == nil {
		return nil, nil
	}
	if lastTurn != nil {
		ok, err := d.progressGate(session, lastTurn, activity)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, nil
		}
	}
	now := uint64(time.Now().UnixMilli())
	if now < d.noProgressBackoffUntilMS || now < d.parkedRefusalUntilMS || d.PendingContinuation() {
		return nil, nil
	}
	next := d.state
	next.ContinuationsUsed++
	next.LastReason = nil
	next.LastError = nil
	if e := d.SetState(session, next); e != nil {
		return nil, e
	}
	m := GoalContextMessage(d.state, GoalContextContinuation)
	d.pendingContinuation.Store(true)
	return &m, nil
}
func (d *GoalDriver) TakeOwedContinuation(session *SessionManager, lastTurn *agent.AssistantMessage, activity TurnActivity) (*types.CustomMessage, error) {
	if !d.owedContinuationForRLMWork || d.PendingContinuation() {
		return nil, nil
	}
	d.owedContinuationForRLMWork = false
	m, e := d.NextContinuationMessage(session, lastTurn, activity)
	if e != nil || m == nil && d.state.Status == types.GoalStatusActive {
		d.owedContinuationForRLMWork = true
	}
	return m, e
}
func (d *GoalDriver) PendingContinuationHandle() *atomic.Bool { return &d.pendingContinuation }
func (d *GoalDriver) RollbackContinuationMint(session *SessionManager) error {
	if d.state.ContinuationsUsed == 0 {
		d.ContinuationConsumed()
		return nil
	}
	next := d.state
	next.ContinuationsUsed--
	e := d.SetState(session, next)
	d.ContinuationConsumed()
	return e
}
func (d *GoalDriver) BackoffWakeAt() *uint64 {
	now := uint64(time.Now().UnixMilli())
	if d.state.Status != types.GoalStatusActive || d.noProgressBackoffUntilMS <= now {
		return nil
	}
	v := d.noProgressBackoffUntilMS
	return &v
}
func (d *GoalDriver) TakeBackoffWakeAt() *uint64 {
	if d.state.Status != types.GoalStatusActive || d.noProgressBackoffUntilMS == 0 {
		return nil
	}
	v := d.noProgressBackoffUntilMS
	d.noProgressBackoffUntilMS = 0
	return &v
}
func (d *GoalDriver) NoProgressStreak() uint32 { return d.noProgressStreak }

func (d *GoalDriver) setState(session *SessionManager, next types.GoalState) error {
	return d.SetState(session, next)
}
func (d *GoalDriver) recordFailedTurn(session *SessionManager, errorMessage, providerFailureKind *string) error {
	return d.RecordFailedTurn(session, errorMessage, providerFailureKind)
}

func IsBranchSeedable(session *SessionManager) bool { return !session.HasNonBootstrapEntries() }
