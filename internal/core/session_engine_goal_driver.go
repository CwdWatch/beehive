package core

import (
	"encoding/json"
	"fmt"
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
	state                      types.GoalState
	accountedMessages          map[string]struct{}
	owedContinuationForRLMWork bool
	pendingContinuation        atomic.Bool
	noProgressStreak           uint32
	noProgressBackoffUntilMs   uint64
	parkedRefusalUntilMs       uint64
	countedNoProgressTurnMs    *int64
	billedTokens               atomic.Uint64
}

func NewGoalDriver() *GoalDriver {
	return &GoalDriver{state: types.EmptyGoalState(), accountedMessages: map[string]struct{}{}}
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
	return session.ActiveGoalState()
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
	d.state = NormalizeGoalState(s)
	if d.state.NoProgressStreak != nil {
		d.noProgressStreak = *d.state.NoProgressStreak
	}
	d.noProgressBackoffUntilMs = 0
	d.parkedRefusalUntilMs = 0
	d.countedNoProgressTurnMs = d.state.NoProgressTurnMs
	d.ContinuationConsumed()
}
func (d *GoalDriver) ReloadFromBranch(session *SessionManager, rule GoalBranchReload) {
	prev := d.state
	next := NormalizeGoalState(LatestPersistedGoalState(session))
	if rule == GoalBranchReloadSameTimeline && next.GoalID != nil && next.GoalID == prev.GoalID {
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
	d.noProgressBackoffUntilMs = 0
	d.parkedRefusalUntilMs = 0
	d.countedNoProgressTurnMs = next.NoProgressTurnMs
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
	var v any
	if e = json.Unmarshal(b, &v); e != nil {
		return e
	}
	if e = session.AppendCustomEntry(GoalStateCustomType, &v); e != nil {
		return e
	}
	if e = session.FlushNow(); e != nil {
		return e
	}
	if next.Status != types.GoalStatusActive {
		d.ContinuationConsumed()
	}
	d.state = next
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
	d.noProgressBackoffUntilMs = 0
	d.parkedRefusalUntilMs = 0
	d.countedNoProgressTurnMs = nil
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
		d.countedNoProgressTurnMs = nil
		d.noProgressBackoffUntilMs = 0
		d.parkedRefusalUntilMs = 0
	}
	if exhausted {
		return nil, nil
	}
	d.billedTokens.Store(0)
	m := GoalContextMessage(d.state, GoalContextContinuation)
	return &m, nil
}
func (d *GoalDriver) Update(session *SessionManager, objectiveText *string, tokenBudget *uint64) (*types.CustomMessage, error) {
	if d.state.Objective == nil || d.state.Status == types.GoalStatusIdle || d.state.Status == types.GoalStatusComplete {
		return nil, fmt.Errorf("cannot update goal because this thread has no open goal")
	}
	if objectiveText == nil && tokenBudget == nil {
		return nil, fmt.Errorf("goal update needs an objective or a token_budget")
	}
	objective := d.state.Objective
	if objectiveText != nil {
		v, e := ValidateGoalObjective(*objectiveText)
		if e != nil {
			return nil, e
		}
		objective = &v
	}
	budget, e := ValidateGoalBudget(tokenBudget)
	if e != nil {
		return nil, e
	}
	if budget == nil {
		budget = d.state.TokenBudget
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
func (d *GoalDriver) FinishForTerminalMessage(session *SessionManager, stopReason types.StopReason, errorMessage *string) error {
	if stopReason != types.StopReasonError {
		return nil
	}
	return d.RecordFailedTurn(session, errorMessage, nil)
}
func (d *GoalDriver) RecordFailedTurn(session *SessionManager, errorMessage, providerFailureKind *string) error {
	if d.state.Status != types.GoalStatusActive {
		return nil
	}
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
	if providerFailureKind != nil && (*providerFailureKind == "refusal" || *providerFailureKind == "safety") {
		d.noProgressBackoffUntilMs = 0
	} else {
		d.noProgressBackoffUntilMs = uint64(time.Now().UnixMilli() + 300000)
	}
	return nil
}
func GoalContextMessage(s types.GoalState, kind GoalContextKind) types.CustomMessage {
	b, _ := json.Marshal(GoalContextDetails{Kind: kind, GoalID: s.GoalID, Objective: valueOrEmpty(s.Objective), Status: s.Status, ContinuationsUsed: s.ContinuationsUsed})
	return types.CustomMessage{CustomType: GoalContextCustomType, Content: types.UserContent{Text: string(b)}, Display: true, Timestamp: uint64(time.Now().UnixMilli())}
}
func valueOrEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
func (d *GoalDriver) NextContinuationMessage(session *SessionManager, lastTurn *types.AssistantMessage) (*types.CustomMessage, error) {
	if d.state.Status != types.GoalStatusActive || d.state.Objective == nil {
		return nil, nil
	}
	if lastTurn != nil {
		ok, err := d.ProgressGate(session, lastTurn)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, nil
		}
	}
	now := uint64(time.Now().UnixMilli())
	if now < d.noProgressBackoffUntilMs || now < d.parkedRefusalUntilMs || d.PendingContinuation() {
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
func (d *GoalDriver) TakeOwedContinuation(session *SessionManager, lastTurn *types.AssistantMessage) (*types.CustomMessage, error) {
	if !d.owedContinuationForRLMWork || d.PendingContinuation() {
		return nil, nil
	}
	d.owedContinuationForRLMWork = false
	m, e := d.NextContinuationMessage(session, lastTurn)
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
	if d.state.Status != types.GoalStatusActive || d.noProgressBackoffUntilMs <= now {
		return nil
	}
	v := d.noProgressBackoffUntilMs
	return &v
}
func (d *GoalDriver) TakeBackoffWakeAt() *uint64 {
	if d.state.Status != types.GoalStatusActive || d.noProgressBackoffUntilMs == 0 {
		return nil
	}
	v := d.noProgressBackoffUntilMs
	d.noProgressBackoffUntilMs = 0
	return &v
}
func (d *GoalDriver) NoProgressStreak() uint32 { return d.noProgressStreak }

const GoalBackoffWakeCronLabel = "goal-backoff-wake"
const GoalBackoffWakeMarkerText = "<goal_backoff_wake>\nThe goal continuation backoff window has elapsed; this wake is automatic. Continue the goal work from where it stopped.\n</goal_backoff_wake>"

func TurnProducedNoOutput(turn *types.AssistantMessage) bool {
	for _, p := range turn.Content {
		if p.Type == "toolCall" || p.ToolCall != nil {
			return false
		}
		if p.Text != nil && p.Text.Text != "" {
			return false
		}
		if p.Thinking != nil && p.Thinking.Thinking != "" {
			return false
		}
	}
	return true
}
func (d *GoalDriver) ProgressGate(session *SessionManager, turn *types.AssistantMessage) (bool, error) {
	thisGoal := d.state.CreatedAt == nil || turn.Timestamp > *d.state.CreatedAt
	newTurn := d.countedNoProgressTurnMs == nil || int64(turn.Timestamp) > *d.countedNoProgressTurnMs
	if thisGoal && turn.StopReason == types.StopReasonError {
		reason := "Assistant response failed"
		if turn.ErrorMessage != nil && *turn.ErrorMessage != "" {
			reason = *turn.ErrorMessage
		}
		if e := d.RecordFailedTurn(session, &reason, nil); e != nil {
			return false, e
		}
		return false, nil
	}
	if thisGoal && newTurn {
		if TurnProducedNoOutput(turn) {
			stamp := int64(turn.Timestamp)
			d.countedNoProgressTurnMs = &stamp
			d.noProgressStreak++
			delay := uint64(10000)
			for i := uint32(1); i < d.noProgressStreak && delay < 300000; i++ {
				delay *= 2
			}
			if delay > 300000 {
				delay = 300000
			}
			d.noProgressBackoffUntilMs = uint64(time.Now().UnixMilli()) + delay
			next := d.state
			next.NoProgressStreak = &d.noProgressStreak
			next.NoProgressTurnMs = &stamp
			if e := d.SetState(session, next); e != nil {
				return false, e
			}
			return false, nil
		}
		if d.noProgressStreak != 0 {
			d.noProgressStreak = 0
			d.noProgressBackoffUntilMs = 0
			d.parkedRefusalUntilMs = 0
			stamp := int64(turn.Timestamp)
			d.countedNoProgressTurnMs = &stamp
			zero := uint32(0)
			next := d.state
			next.NoProgressStreak = &zero
			next.NoProgressTurnMs = &stamp
			if e := d.SetState(session, next); e != nil {
				return false, e
			}
		}
	}
	return true, nil
}
