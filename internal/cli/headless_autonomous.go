package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// AutonomousRuntimeConfig converts typed CLI flags into the session's wire config.
func AutonomousRuntimeConfig(config AutonomousConfig) core.AgentAutonomousConfig {
	enabled := true
	cfg := core.AgentAutonomousConfig{Enabled: &enabled, MaxContinuations: uint32PointerTo64(config.MaxContinuations), MaxTurns: uint32PointerTo64(config.MaxTurns), MaxTokens: config.MaxTokens, TimeoutMS: config.TimeoutMs}
	if config.Gates != nil {
		cfg.Gates = &core.AgentAutonomousGateConfig{Commands: append([]string(nil), config.Gates.Commands...), MaxRetries: uint32PointerTo64(config.Gates.MaxRetries), TimeoutMS: config.Gates.TimeoutMs}
	}
	return cfg
}
func uint32PointerTo64(value *uint32) *uint64 {
	if value == nil {
		return nil
	}
	n := uint64(*value)
	return &n
}

type HeadlessAutonomous struct {
	stateMu   sync.Mutex
	state     core.AutonomousRuntimeState
	driver    core.ShellAutonomousDriver
	heldMu    sync.Mutex
	held      *string
	awaitsRLM atomic.Bool
}

func NewHeadlessAutonomous(config *AutonomousConfig, cwd string) *HeadlessAutonomous {
	var runtime *core.AgentAutonomousConfig
	if config != nil {
		value := AutonomousRuntimeConfig(*config)
		runtime = &value
	}
	return newHeadlessAutonomous(core.CreateAutonomousRuntimeState(runtime, nil), cwd)
}
func NewDisabledHeadlessAutonomous(cwd string) *HeadlessAutonomous {
	return newHeadlessAutonomous(core.CreateAutonomousRuntimeState(nil, nil), cwd)
}
func newHeadlessAutonomous(state core.AutonomousRuntimeState, cwd string) *HeadlessAutonomous {
	return &HeadlessAutonomous{state: state, driver: core.NewShellAutonomousDriver(filepath.Clean(cwd))}
}
func (h *HeadlessAutonomous) State() core.AutonomousRuntimeState {
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	return h.state
}
func (h *HeadlessAutonomous) StateHandle() (*sync.Mutex, *core.AutonomousRuntimeState) {
	return &h.stateMu, &h.state
}

// WireAccounting charges only completed assistant messages, matching messageEnd rather than partial streaming updates.
func (h *HeadlessAutonomous) WireAccounting(a *agent.Agent) *agent.Subscription {
	return a.Subscribe(func(event agent.AgentEvent, _ agent.AbortSignal) error {
		if event.Kind != "messageEnd" || event.Message == nil || event.Message.Assistant == nil {
			return nil
		}
		m := event.Message.Assistant
		errored := m.StopReason == agent.StopReasonError
		h.stateMu.Lock()
		h.driver.AccountMessage(&h.state, m.Usage.Input, m.Usage.Output, errored)
		h.stateMu.Unlock()
		return nil
	})
}
func (h *HeadlessAutonomous) AccountMessage(input, output uint64, errored bool) {
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	h.driver.AccountMessage(&h.state, input, output, errored)
}
func (h *HeadlessAutonomous) FollowUp(ctx context.Context, stopReason string) (string, bool) {
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	f := h.driver.AfterTurn(ctx, &h.state, stopReason)
	return f.Text, f.Kind == core.AutonomousContinue
}
func (h *HeadlessAutonomous) FollowUpMessage(ctx context.Context, message *agent.AssistantMessage) (string, bool) {
	if message == nil {
		return "", false
	}
	return h.FollowUp(ctx, string(message.StopReason))
}
func (h *HeadlessAutonomous) HoldThresholdContinuation(text string) {
	h.heldMu.Lock()
	defer h.heldMu.Unlock()
	h.held = &text
}
func (h *HeadlessAutonomous) HoldRLMContinuation() bool {
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	s := &h.state
	if !s.Enabled || autonomousLimitReached(s, time.Now().UnixMilli()) != "" {
		return false
	}
	h.awaitsRLM.Store(true)
	return true
}
func (h *HeadlessAutonomous) TakeHeldContinuation() (string, bool) {
	h.heldMu.Lock()
	defer h.heldMu.Unlock()
	if h.held == nil {
		return "", false
	}
	v := *h.held
	h.held = nil
	return v, true
}
func (h *HeadlessAutonomous) ConsumeRLMContinuationHold() bool { return h.awaitsRLM.Swap(false) }
func (h *HeadlessAutonomous) ExitStderr() string {
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	status := core.AutonomousStatus(&h.state)
	if !status.Enabled {
		return ""
	}
	now := time.Now().UnixMilli()
	reason := autonomousLimitReached(&h.state, now)
	if status.LastGateFailure != nil && len(status.Gates.Commands) > 0 {
		attempt := status.LastGateFailure.Attempt
		for _, n := range status.GateAttempts {
			if n > attempt {
				attempt = n
			}
		}
		limit := ""
		if reason != "" {
			limit = "; autonomous limit reached: " + describeAutonomousLimit(status, reason, now)
		}
		return fmt.Sprintf("Autonomous quality gate still failing after attempt %d/%d: %s%s", attempt, status.Gates.MaxRetries, status.LastGateFailure.ExitText, limit)
	}
	if len(status.Gates.Commands) == 0 && reason != "" {
		return "Autonomous run stopped before terminal evidence; " + describeAutonomousLimit(status, reason, now)
	}
	return ""
}
func autonomousLimitReached(s *core.AutonomousRuntimeState, now int64) core.AutonomousLimitReason {
	if s.ContinuationsUsed >= s.Limits.MaxContinuations {
		return core.AutonomousMaxContinuations
	}
	if s.TurnsUsed >= s.Limits.MaxTurns {
		return core.AutonomousMaxTurns
	}
	if s.TokensUsed >= s.Limits.MaxTokens {
		return core.AutonomousMaxTokens
	}
	if s.StartedAt != nil && now >= 0 && uint64(now) >= *s.StartedAt && uint64(now)-*s.StartedAt >= s.Limits.TimeoutMS {
		return core.AutonomousTimeout
	}
	return ""
}
func describeAutonomousLimit(s core.AgentAutonomousStatus, reason core.AutonomousLimitReason, now int64) string {
	switch reason {
	case core.AutonomousMaxContinuations:
		return fmt.Sprintf("maxContinuations reached (%d/%d)", s.ContinuationsUsed, s.Limits.MaxContinuations)
	case core.AutonomousMaxTurns:
		return fmt.Sprintf("maxTurns reached (%d/%d)", s.TurnsUsed, s.Limits.MaxTurns)
	case core.AutonomousMaxTokens:
		return fmt.Sprintf("maxTokens reached (%d/%d)", s.TokensUsed, s.Limits.MaxTokens)
	case core.AutonomousTimeout:
		elapsed := uint64(0)
		if s.StartedAt != nil && now >= 0 && uint64(now) >= *s.StartedAt {
			elapsed = uint64(now) - *s.StartedAt
		}
		return fmt.Sprintf("timeoutMs reached (%d/%d)", elapsed, s.Limits.TimeoutMS)
	}
	return "autonomous limit reached"
}

type AutonomousContinuationEngine interface {
	GoalOwnsContinuationWakeup() bool
	LatestSettledAssistant() *agent.AssistantMessage
}
type AutonomousTurnBoundary interface {
	AdmitContinuation(context.Context, AutonomousContinuationEngine, types.Model, *string, string) error
}

func (h *HeadlessAutonomous) DeliverRLMContinuation(ctx context.Context, engine AutonomousContinuationEngine, boundary AutonomousTurnBoundary, model types.Model, apiKey *string) (bool, error) {
	if !h.awaitsRLM.Swap(false) {
		return false, nil
	}
	if engine.GoalOwnsContinuationWakeup() {
		return true, nil
	}
	message := engine.LatestSettledAssistant()
	text, ok := h.FollowUpMessage(ctx, message)
	if !ok {
		return true, nil
	}
	return true, boundary.AdmitContinuation(ctx, engine, model, apiKey, text)
}
func (h *HeadlessAutonomous) DriveBoundary(ctx context.Context, engine AutonomousContinuationEngine, boundary AutonomousTurnBoundary, model types.Model, apiKey *string) (bool, error) {
	ran := false
	for {
		text, ok := h.TakeHeldContinuation()
		if !ok {
			break
		}
		if err := boundary.AdmitContinuation(ctx, engine, model, apiKey, text); err != nil {
			return ran, err
		}
		ran = true
	}
	return ran, nil
}
func LatestAssistantError(messages []agent.AgentMessage) (*string, bool) {
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i].Assistant
		if m == nil {
			continue
		}
		if m.StopReason != agent.StopReasonError {
			return nil, true
		}
		return m.ErrorMessage, true
	}
	return nil, false
}
func CustomRowWireValue(row types.CustomMessage) json.RawMessage {
	wire, err := json.Marshal(struct {
		Type   string              `json:"type"`
		Custom types.CustomMessage `json:"custom"`
	}{"custom", row})
	if err != nil {
		return json.RawMessage("null")
	}
	return wire
}
