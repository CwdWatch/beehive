package core

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/types"
)

type BootNoticeRows struct {
	mu   sync.Mutex
	Rows []types.CustomMessage
}

func PushBootNotice(rows *BootNoticeRows, row types.CustomMessage) {
	rows.mu.Lock()
	rows.Rows = append(rows.Rows, row)
	rows.mu.Unlock()
}
func (rows *BootNoticeRows) Drain() []types.CustomMessage {
	rows.mu.Lock()
	defer rows.mu.Unlock()
	out := append([]types.CustomMessage(nil), rows.Rows...)
	rows.Rows = nil
	return out
}
func RestoreNoticeCallback(rows *BootNoticeRows) RestoreCallback {
	return func(result *RestoreResult) { PushBootNotice(rows, StateRestoreNoticeMessage(result)) }
}
func UnavailableSkillsNoticeCallback(rows *BootNoticeRows) UnavailableSkillsCallback {
	return func(errors []SkillImportError) { PushBootNotice(rows, SkillsUnavailableNoticeMessage(errors)) }
}

type SessionStart struct {
	Resumed             bool
	HasThinkingEntry    bool
	HasServiceTierEntry bool
}

func RecordSessionStartEntries(session *SessionManager, start SessionStart, model *Model, thinking ThinkingLevel, tier types.ServiceTier) error {
	level := thinking.String()
	if !start.Resumed {
		if err := session.AppendModelChange(model.Provider, model.ID); err != nil {
			return err
		}
		if err := session.AppendThinkingLevelChange(level); err != nil {
			return err
		}
	} else if !start.HasThinkingEntry {
		if err := session.AppendThinkingLevelChange(level); err != nil {
			return err
		}
	}
	if !start.Resumed || !start.HasServiceTierEntry {
		if err := session.AppendServiceTierChange(&tier); err != nil {
			return err
		}
	}
	return nil
}

// AgentEndListener reset callbacks must capture the agent weakly to avoid a
// listener-owned reference cycle keeping the session alive.
func ResetImageRouteAtAgentEnd(agent *Agent, router ImageModelRouter) {
	weak := agent.Weak()
	agent.Subscribe(func(ctx context.Context, event AgentEvent) error {
		if event.Kind != "agent_end" {
			return nil
		}
		router.SwapTarget(nil)
		if current := weak.Upgrade(); current != nil {
			current.SetModelOverride(nil)
		}
		return nil
	})
}
func ChargeBilledRowsTo(store RlmChildUsageStore, goalDriver *GoalDriver, telemetry *SessionTelemetry) {
	charge := goalDriver.BilledRowRecorder()
	store.ObserveBilledRows(func(row BilledRow) {
		charge(row.Usage)
		if telemetry != nil {
			telemetry.NoteBilledCall(row.Usage)
		}
	})
}

type ShouldStopAfterTurnFunc func(context.Context) (bool, error)

func StopAfterTurnHook(steering func() bool, boundary ShouldStopAfterTurnFunc) ShouldStopAfterTurnFunc {
	return func(ctx context.Context) (bool, error) {
		if steering != nil && steering() {
			return true, nil
		}
		if boundary != nil {
			return boundary(ctx)
		}
		return false, nil
	}
}

type ModelInfo struct {
	ID, Provider string
	Input        []string
}

func ResolveModelInfo(full *types.Model, model *Model) ModelInfo {
	if full != nil {
		return ModelInfo{ID: full.ID, Provider: full.Provider, Input: full.Input}
	}
	return ModelInfo{ID: model.ID, Provider: model.Provider, Input: []string{}}
}
