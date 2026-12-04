package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/core"
)

// AutonomousRuntimeConfig converts typed CLI flags into the session's wire config.
func AutonomousRuntimeConfig(c AutonomousConfig) core.AgentAutonomousConfig {
	enabled := true
	cfg := core.AgentAutonomousConfig{Enabled: &enabled, MaxContinuations: uint32PointerTo64(c.MaxContinuations), MaxTurns: uint32PointerTo64(c.MaxTurns), MaxTokens: c.MaxTokens, TimeoutMS: c.TimeoutMs}
	if c.Gates != nil {
		g := core.AgentAutonomousGateConfig{Commands: append([]string(nil), c.Gates.Commands...), MaxRetries: uint32PointerTo64(c.Gates.MaxRetries), TimeoutMS: c.Gates.TimeoutMs}
		cfg.Gates = &g
	}
	return cfg
}
func uint32PointerTo64(v *uint32) *uint64 {
	if v == nil {
		return nil
	}
	n := uint64(*v)
	return &n
}

// HeadlessAutonomous owns the run state, shell gate driver, and deferred continuation.
type HeadlessAutonomous struct {
	mu        sync.Mutex
	state     core.AutonomousRuntimeState
	driver    core.ShellAutonomousDriver
	held      *string
	awaitsRLM atomic.Bool
}

func NewHeadlessAutonomous(c *AutonomousConfig, cwd string) *HeadlessAutonomous {
	var cfg *core.AgentAutonomousConfig
	if c != nil {
		v := AutonomousRuntimeConfig(*c)
		cfg = &v
	}
	return &HeadlessAutonomous{state: core.CreateAutonomousRuntimeState(cfg, nil), driver: core.NewShellAutonomousDriver(filepath.Clean(cwd))}
}
func (h *HeadlessAutonomous) State() core.AutonomousRuntimeState {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state
}
func (h *HeadlessAutonomous) AccountMessage(input, output uint64, errored bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.driver.AccountMessage(&h.state, input, output, errored)
}
func (h *HeadlessAutonomous) FollowUp(ctx context.Context, stopReason string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f := h.driver.AfterTurn(ctx, &h.state, stopReason)
	if f.Kind != core.AutonomousContinue {
		return "", false
	}
	return f.Text, true
}
func (h *HeadlessAutonomous) HoldThresholdContinuation(text string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.held = &text
}
func (h *HeadlessAutonomous) HoldRLMContinuation() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.state.Enabled {
		return false
	}
	h.awaitsRLM.Store(true)
	return true
}
func (h *HeadlessAutonomous) TakeHeldContinuation() (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held == nil {
		return "", false
	}
	v := *h.held
	h.held = nil
	return v, true
}
func (h *HeadlessAutonomous) ConsumeRLMContinuationHold() bool { return h.awaitsRLM.Swap(false) }
func (h *HeadlessAutonomous) ExitStderr() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := core.AutonomousStatus(&h.state)
	if !s.Enabled {
		return ""
	}
	if s.LastGateFailure != nil && len(s.Gates.Commands) > 0 {
		latest := uint64(0)
		for _, n := range s.GateAttempts {
			if n > latest {
				latest = n
			}
		}
		return fmt.Sprintf("Autonomous quality gate still failing after attempt %d/%d: %s", latest, s.Gates.MaxRetries, s.LastGateFailure.ExitText)
	}
	if len(s.Gates.Commands) == 0 && s.TurnsUsed >= s.Limits.MaxTurns {
		return "Autonomous run stopped before terminal evidence; maximum turns reached"
	}
	return ""
}
