package core

import (
	"context"
	"sync"
	"weak"

	"github.com/csmoke66/beehive/internal/agent"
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
	return func(errors []SkillImportError) {
		pairs := make([][2]string, 0, len(errors))
		for _, issue := range errors {
			pairs = append(pairs, [2]string{issue.ImportName, issue.Error})
		}
		PushBootNotice(rows, types.CustomMessage{CustomType: PythonSkillsUnavailableCustomType, Content: types.UserContent{Text: SkillsUnavailableNoticeContent(pairs)}, Display: true, Timestamp: NowMillis(), Rest: types.NewOrderedObject()})
	}
}

type SessionStart struct {
	Resumed             bool
	HasThinkingEntry    bool
	HasServiceTierEntry bool
}

func RecordSessionStartEntries(session *SessionManager, start SessionStart, model *Model, thinking ThinkingLevel, tier types.ServiceTier) error {
	level := string(thinking)
	if !start.Resumed {
		if _, err := session.AppendModelChange(model.Provider, model.ID); err != nil {
			return err
		}
		if _, err := session.AppendThinkingLevelChange(level); err != nil {
			return err
		}
	} else if !start.HasThinkingEntry {
		if _, err := session.AppendThinkingLevelChange(level); err != nil {
			return err
		}
	}
	if !start.Resumed || !start.HasServiceTierEntry {
		if _, err := session.AppendServiceTierChange(&tier); err != nil {
			return err
		}
	}
	return nil
}

// AgentEndListener reset callbacks must capture the agent weakly to avoid a
// listener-owned reference cycle keeping the session alive.
func ResetImageRouteAtAgentEnd(loop *agent.Agent, router *ImageModelRouter) {
	weakLoop := weak.Make(loop)
	loop.Subscribe(func(event agent.AgentEvent, _ agent.AbortSignal) error {
		if event.Kind != "agent_end" {
			return nil
		}
		router.SwapTarget(nil)
		if current := weakLoop.Value(); current != nil {
			current.SetModelOverride(nil)
		}
		return nil
	})
}
func ChargeBilledRowsTo(ctx context.Context, store RlmChildUsageStore, goalDriver *GoalDriver, telemetry *SessionTelemetry) error {
	charge := goalDriver.BilledRowRecorder()
	return store.ObserveBilledRows(ctx, func(row BilledRow) {
		charge(&row.Usage)
		if telemetry != nil {
			telemetry.NoteChildUsageAttributed(row.Usage)
		}
	})
}

type ShouldStopAfterTurnFunc func(context.Context) (bool, error)

func StopAfterTurnHook(steering func() bool, boundary ShouldStopAfterTurnFunc) agent.ShouldStopAfterTurnFn {
	return func(ctx context.Context, _ agent.ShouldStopAfterTurnContext) (bool, error) {
		if steering != nil && steering() {
			return true, nil
		}
		if boundary != nil {
			return boundary(ctx)
		}
		return false, nil
	}
}

func ResolveModelInfo(full *types.Model, model *Model) ModelInfo {
	if full != nil {
		return ModelInfo{ID: full.ID, Provider: full.Provider, Input: full.Input}
	}
	return ModelInfo{ID: model.ID, Provider: model.Provider, Input: []types.ModelInput{}}
}
