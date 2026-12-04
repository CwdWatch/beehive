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
