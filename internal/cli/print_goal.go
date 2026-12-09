package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

type goalQueueLane uint8

const (
	goalSteering goalQueueLane = iota
	goalFollowUp
)

type queuedGoalTurn struct {
	message types.CustomMessage
	lane    goalQueueLane
}

// PrintGoalSurface owns goal accounting and JSON queue/action frames for one print run.
type PrintGoalSurface struct {
	jsonMode           bool
	sink               boundaryEventSink
	budgetCrossed      atomic.Bool
	mu                 sync.Mutex
	queued             *queuedGoalTurn
	activeLabel        *string
	runningAtTurnStart atomic.Bool
	lastAction         json.RawMessage
	lastGoal           json.RawMessage
}

func NewPrintGoalSurface(jsonMode bool, sink boundaryEventSink) *PrintGoalSurface {
	return &PrintGoalSurface{jsonMode: jsonMode, sink: sink}
}
func (s *PrintGoalSurface) emit(event map[string]any) {
	if s.jsonMode && s.sink != nil {
		s.sink(event)
	}
}
func (s *PrintGoalSurface) SeedPublishBaseline(engine *core.SessionEngine) {
	goal := core.GoalUpdateDedupeProjection(engine.GoalState())
	raw, _ := json.Marshal(goal)
	s.mu.Lock()
	s.lastGoal = raw
	s.mu.Unlock()
}
func (s *PrintGoalSurface) publishGoal(engine *core.SessionEngine, force bool) {
	goal := engine.GoalState()
	projection := core.GoalUpdateDedupeProjection(goal)
	raw, _ := json.Marshal(projection)
	s.mu.Lock()
	changed := force || !bytes.Equal(s.lastGoal, raw)
	if changed {
		s.lastGoal = raw
	}
	s.mu.Unlock()
	if changed {
		s.emit(map[string]any{"type": "goal_update", "goal": goal})
	}
}
func (s *PrintGoalSurface) action(snapshot map[string]any) {
	raw, _ := json.Marshal(snapshot)
	s.mu.Lock()
	same := bytes.Equal(s.lastAction, raw)
	if !same {
		s.lastAction = raw
	}
	s.mu.Unlock()
	if !same {
		s.emit(map[string]any{"type": "session_action_update", "actions": snapshot})
	}
}
func goalMessageText(message types.CustomMessage) string {
	if len(message.Content.Blocks) == 0 {
		return message.Content.Text
	}
	parts := make([]string, 0, len(message.Content.Blocks))
	for _, block := range message.Content.Blocks {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		} else {
			parts = append(parts, "")
		}
	}
	return strings.Join(parts, "\n")
}
func (s *PrintGoalSurface) queue(message types.CustomMessage, lane goalQueueLane) {
	s.mu.Lock()
	s.queued = &queuedGoalTurn{message: message, lane: lane}
	s.mu.Unlock()
	preview := goalMessageText(message)
	frame := map[string]any{"queuedCount": 1, "steering": []string{}, "followUps": []string{}}
	if lane == goalSteering {
		frame["steering"] = []string{preview}
	} else {
		frame["followUps"] = []string{preview}
	}
	s.action(frame)
}
func (s *PrintGoalSurface) take(lane goalQueueLane) *types.CustomMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.queued == nil || s.queued.lane != lane {
		return nil
	}
	row := s.queued.message
	s.queued = nil
	return &row
}
func (s *PrintGoalSurface) TakeBudgetSteer() *types.CustomMessage {
	if !s.budgetCrossed.Swap(false) {
		return nil
	}
	return s.take(goalSteering)
}
func (s *PrintGoalSurface) TakeThresholdContinuation() *types.CustomMessage {
	return s.take(goalFollowUp)
}
func (s *PrintGoalSurface) actionPhase(phase, label string) {
	s.mu.Lock()
	s.activeLabel = &label
	s.mu.Unlock()
	s.action(map[string]any{"queuedCount": 0, "steering": []string{}, "followUps": []string{}, "active": map[string]any{"kind": "turn", "phase": phase, "label": label}})
}
func (s *PrintGoalSurface) running() {
	s.mu.Lock()
	label := s.activeLabel
	s.activeLabel = nil
	s.mu.Unlock()
	if label == nil {
		return
	}
	s.action(map[string]any{"queuedCount": 0, "steering": []string{}, "followUps": []string{}, "active": map[string]any{"kind": "turn", "phase": "running", "label": *label}})
}
func (s *PrintGoalSurface) EmitCommandPhase(phase, label string) {
	s.action(map[string]any{"queuedCount": 0, "steering": []string{}, "followUps": []string{}, "active": map[string]any{"kind": "session_command", "phase": phase, "label": label}})
}
func (s *PrintGoalSurface) EmitCommandQueueHold(label string, row *types.CustomMessage) {
	if row == nil {
		return
	}
	s.action(map[string]any{"queuedCount": 1, "steering": []string{}, "followUps": []string{goalMessageText(*row)}, "active": map[string]any{"kind": "session_command", "phase": "running", "label": label}})
}
func (s *PrintGoalSurface) EmitCommandQueueDrain(row *types.CustomMessage) {
	if row == nil {
		return
	}
	s.action(map[string]any{"queuedCount": 1, "steering": []string{}, "followUps": []string{goalMessageText(*row)}})
}
func (s *PrintGoalSurface) EmitQueueIdle() { s.queueIdle() }
func (s *PrintGoalSurface) EmitRowPair(row types.CustomMessage) {
	value := customRowWireValue(row)
	s.emit(map[string]any{"type": "message_start", "message": value})
	s.emit(map[string]any{"type": "message_end", "message": value})
}
func (s *PrintGoalSurface) EmitStreamEvent(event map[string]any)         { s.emit(event) }
func (s *PrintGoalSurface) PublishGoalForced(engine *core.SessionEngine) { s.publishGoal(engine, true) }
func (s *PrintGoalSurface) queueIdle() {
	s.mu.Lock()
	s.activeLabel = nil
	s.mu.Unlock()
	s.action(map[string]any{"queuedCount": 0, "steering": []string{}, "followUps": []string{}})
}
func (s *PrintGoalSurface) ArmRunningFrameAtTurnStart() { s.runningAtTurnStart.Store(true) }
func (s *PrintGoalSurface) WireAccounting(engine *core.SessionEngine, a *agent.Agent) *agent.Subscription {
	return a.Subscribe(func(event agent.AgentEvent, _ agent.AbortSignal) error {
		if event.Kind == "messageEnd" && event.Message != nil && event.Message.Assistant != nil {
			assistant := event.Message.Assistant
			if assistant.StopReason != agent.StopReasonError && assistant.StopReason != agent.StopReasonAborted {
				outcome, err := engine.RecordGoalUsage(fmt.Sprintf("a-%d", assistant.Timestamp), types.Usage{
					Input:       assistant.Usage.Input,
					Output:      assistant.Usage.Output,
					CacheRead:   assistant.Usage.CacheRead,
					CacheWrite:  assistant.Usage.CacheWrite,
					TotalTokens: assistant.Usage.TotalTokens,
					Cost: types.UsageCost{
						Input:      types.JsNumber(assistant.Usage.Cost.Input),
						Output:     types.JsNumber(assistant.Usage.Cost.Output),
						CacheRead:  types.JsNumber(assistant.Usage.Cost.CacheRead),
						CacheWrite: types.JsNumber(assistant.Usage.Cost.CacheWrite),
						Total:      types.JsNumber(assistant.Usage.Cost.Total),
					},
				})
				if err != nil {
					fmt.Fprintf(os.Stderr, "bh-cli: goal usage accounting persist failed: %v\n", err)
				} else if outcome == core.UsageOutcomeBudgetReached {
					if row := engine.GoalBudgetLimitSteer(); row != nil {
						s.budgetCrossed.Store(true)
						s.queue(*row, goalSteering)
					}
				}
			}
		}
		if event.Kind == "agentStart" && !s.runningAtTurnStart.Load() {
			s.running()
		}
		if event.Kind == "turnStart" && s.runningAtTurnStart.Swap(false) {
			s.running()
		}
		s.publishGoal(engine, false)
		return nil
	})
}
func (s *PrintGoalSurface) NaturalContinuation(ctx context.Context, engine *core.SessionEngine, model types.Model, unsettled bool) (GoalContinuationDecision, error) {
	s.mu.Lock()
	queued := s.queued != nil
	s.mu.Unlock()
	if queued {
		return GoalContinuationDecision{Kind: GoalContinuationQueuedInput}, nil
	}
	if engine.TurnBoundary.CompactionScheduled() {
		return GoalContinuationDecision{Kind: GoalContinuationRequestedCompaction}, nil
	}
	threshold := engine.Session.AutoCompactionDue(model)
	decision := engine.ConsultGoalContinuation(core.ContinuationTriggerTurnEnd, core.GoalContinuationBlockers{WorkUnsettled: unsettled})
	if decision.Err != nil {
		return GoalContinuationDecision{}, decision.Err
	}
	switch decision.Kind {
	case "owed":
		return GoalContinuationDecision{Kind: GoalContinuationHeldForRLMWork}, nil
	case "minted":
		if decision.Message == nil {
			return GoalContinuationDecision{Kind: GoalContinuationFallThrough}, nil
		}
		s.publishGoal(engine, false)
		if threshold {
			s.queue(*decision.Message, goalFollowUp)
			return GoalContinuationDecision{Kind: GoalContinuationThresholdDue}, nil
		}
		engine.ClearPendingGoalContinuation()
		row, ok := core.CustomMessageToLoopRow(*decision.Message)
		if !ok {
			return GoalContinuationDecision{Kind: GoalContinuationFallThrough}, nil
		}
		return GoalContinuationDecision{Kind: GoalContinuationGoalRow, Rows: []agent.AgentMessage{row}}, nil
	default:
		if threshold {
			return GoalContinuationDecision{Kind: GoalContinuationThresholdDue}, nil
		}
		return GoalContinuationDecision{Kind: GoalContinuationFallThrough}, nil
	}
}
func compactGoalText(text string, max int) string {
	compact := strings.Join(strings.Fields(text), " ")
	r := []rune(compact)
	if len(r) <= max {
		return compact
	}
	keep := max - 3
	if keep < 0 {
		keep = 0
	}
	return strings.TrimRight(string(r[:keep]), " \t\n\r") + "..."
}

// DriveBoundary admits pending goal turns and reports whether any ran.
func (s *PrintGoalSurface) DriveBoundary(ctx context.Context, engine *core.SessionEngine, boundary *TurnBoundary, model types.Model, apiKey *string) (bool, error) {
	ran := false
	for {
		row := s.TakeThresholdContinuation()
		if row != nil {
			if engine.GoalState().Status == types.GoalStatusActive {
				if err := s.runQueuedTurn(ctx, engine, boundary, model, apiKey, row); err != nil {
					return ran, err
				}
				ran = true
				continue
			}
		}
		row = s.TakeBudgetSteer()
		if row != nil {
			if err := s.runQueuedTurn(ctx, engine, boundary, model, apiKey, row); err != nil {
				return ran, err
			}
			ran = true
			continue
		}
		last := engine.LatestSettledAssistant()
		if last != nil && last.StopReason == agent.StopReasonError {
			if err := engine.FailGoalForTerminalError(last.ErrorMessage, nil); err != nil {
				return ran, err
			}
			s.publishGoal(engine, false)
			return ran, nil
		}
		wake := engine.TakeGoalBackoffWakeAt()
		if wake == nil {
			return ran, nil
		}
		now := uint64(time.Now().UnixMilli())
		if *wake > now {
			timer := time.NewTimer(time.Duration(*wake-now) * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ran, ctx.Err()
			case <-timer.C:
			}
		}
		if err := boundary.admitContinuation(ctx, engine, model, apiKey, core.GoalBackoffWakeMarkerText); err != nil {
			return ran, err
		}
		ran = true
	}
}
func (s *PrintGoalSurface) runSessionCommandContinuation(ctx context.Context, engine *core.SessionEngine, boundary *TurnBoundary, model types.Model, apiKey *string, row *types.CustomMessage) error {
	label := compactGoalText(goalMessageText(*row), 160)
	s.ArmRunningFrameAtTurnStart()
	s.actionPhase("preparing", label)
	s.actionPhase("committing", label)
	if err := boundary.runPreTurn(ctx, engine, model, apiKey); err != nil {
		return err
	}
	if _, err := engine.Session.PromptInjectedMessage(ctx, row); err != nil {
		return err
	}
	if err := engine.Session.Agent.WaitForIdle(ctx); err != nil {
		return err
	}
	if err := boundary.runAtSettledTurn(ctx, engine, model, apiKey); err != nil {
		return err
	}
	if last := engine.LatestSettledAssistant(); last != nil && last.StopReason == agent.StopReasonError {
		if err := engine.FailGoalForTerminalError(last.ErrorMessage, nil); err != nil {
			return err
		}
		s.publishGoal(engine, false)
	}
	s.queueIdle()
	return nil
}

func (s *PrintGoalSurface) runQueuedTurn(ctx context.Context, engine *core.SessionEngine, boundary *TurnBoundary, model types.Model, apiKey *string, row *types.CustomMessage) error {
	engine.ClearPendingGoalContinuation()
	label := compactGoalText(goalMessageText(*row), 160)
	s.actionPhase("preparing", label)
	s.actionPhase("committing", label)
	if err := boundary.runPreTurn(ctx, engine, model, apiKey); err != nil {
		return err
	}
	if _, err := engine.Session.PromptInjectedMessage(ctx, row); err != nil {
		return err
	}
	if err := engine.Session.Agent.WaitForIdle(ctx); err != nil {
		return err
	}
	s.queueIdle()
	return boundary.runAtSettledTurn(ctx, engine, model, apiKey)
}

// Legacy JSON goal display helpers remain available to command callers.
type GoalSnapshot struct {
	ID          string  `json:"id,omitempty"`
	Objective   string  `json:"objective"`
	Status      string  `json:"status"`
	TokenBudget *uint32 `json:"tokenBudget,omitempty"`
	TokensUsed  uint64  `json:"tokensUsed,omitempty"`
}

func FormatGoal(g GoalSnapshot) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Goal: %s\nStatus: %s", g.Objective, g.Status)
	if g.TokenBudget != nil {
		fmt.Fprintf(&b, "\nToken budget: %d", *g.TokenBudget)
		if g.TokensUsed > 0 {
			fmt.Fprintf(&b, " (%d used)", g.TokensUsed)
		}
	}
	return b.String()
}
func PrintGoalJSON(raw json.RawMessage) {
	var g GoalSnapshot
	if json.Unmarshal(raw, &g) != nil {
		fmt.Println(string(raw))
		return
	}
	fmt.Println(FormatGoal(g))
}
