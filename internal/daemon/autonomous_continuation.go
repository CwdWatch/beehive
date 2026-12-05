package daemon

import (
	"context"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

const AutonomousQueueKey = "autonomous:continuation"

// AutonomousContinuationGate holds one continuation until descendant work settles.
type AutonomousContinuationGate struct {
	mu             sync.Mutex
	held           string
	heldMessage    agent.AssistantMessage
	awaitsWork     bool
	backgroundBash func() int
	admit          func(string)
	purge          func()
}

// SetHooks configures worker-owned queue admission and cancellation callbacks.
func (g *AutonomousContinuationGate) SetHooks(admit func(string), purge func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.admit, g.purge = admit, purge
}

// SetBackgroundBashProbe installs a live count of kernel background processes.
func (g *AutonomousContinuationGate) SetBackgroundBashProbe(probe func() int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.backgroundBash = probe
}

// Hold stores a continuation if work remains, otherwise it admits immediately.
func (g *AutonomousContinuationGate) Hold(text string) bool {
	g.mu.Lock()
	if g.backgroundBash != nil && g.backgroundBash() > 0 {
		g.held, g.awaitsWork = text, true
		g.mu.Unlock()
		return false
	}
	admit := g.admit
	g.mu.Unlock()
	if admit != nil {
		admit(text)
	}
	return true
}

// WorkSettled releases a held continuation once no background work remains.
func (g *AutonomousContinuationGate) WorkSettled() bool {
	g.mu.Lock()
	if !g.awaitsWork || (g.backgroundBash != nil && g.backgroundBash() > 0) {
		g.mu.Unlock()
		return false
	}
	text, admit := g.held, g.admit
	g.held, g.awaitsWork = "", false
	g.mu.Unlock()
	if admit != nil {
		admit(text)
	}
	return true
}

// HoldRLM defers the next continuation until descendants and background shells settle.
func (g *AutonomousContinuationGate) HoldRLM(message agent.AssistantMessage) {
	g.mu.Lock()
	g.heldMessage, g.awaitsWork = message, true
	g.mu.Unlock()
}

// HoldThreshold retains text until the compaction boundary is finished.
func (g *AutonomousContinuationGate) HoldThreshold(text string) {
	g.mu.Lock()
	g.held, g.awaitsWork = text, true
	g.mu.Unlock()
}

// Clear withdraws held work and purges any already queued continuation.
func (g *AutonomousContinuationGate) Clear() {
	g.mu.Lock()
	g.held, g.awaitsWork = "", false
	purge := g.purge
	g.mu.Unlock()
	if purge != nil {
		purge()
	}
}

// Held reports whether delivery is waiting on background work.
func (g *AutonomousContinuationGate) Held() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.awaitsWork
}

// InstallAutonomousContinuationHook mirrors the session's natural turn-end policy.
// It is safe to call repeatedly when a core session is rebuilt or adopted.
func (e *AgentSessionEngine) InstallAutonomousContinuationHook(a *agent.Agent) {
	if a == nil {
		return
	}
	a.SetContinuationHook(func(ctx context.Context, turn agent.ShouldStopAfterTurnContext, signal agent.AbortSignal) ([]agent.AgentMessage, error) {
		if signal.IsAborted() || e.SessionIsClosed() {
			return nil, nil
		}
		if a.HasQueuedMessages() {
			return nil, nil
		}
		handles := e.LiveHandles()
		if handles == nil {
			return nil, nil
		}
		if handles.Session != nil && handles.Session.GoalOwnsContinuationWakeup() {
			return nil, nil
		}
		if handles.AutonomousBoundary.TurnBoundary != nil && handles.AutonomousBoundary.TurnBoundary.CompactionScheduled() {
			return nil, nil
		}
		children := e.HasRunningSubagents()
		bash := handles.BackgroundBashProbe != nil && handles.BackgroundBashProbe() > 0
		if children || bash {
			e.autonomousContinuation.HoldRLM(turn.Message)
			return nil, nil
		}
		if handles.AutonomousBoundary.Session != nil && handles.AutonomousBoundary.Session.Session != nil {
			if model, err := e.SessionModel(); err == nil && handles.AutonomousBoundary.Session.Session.AutoCompactionDue(model) {
				if text := e.autonomousFollowUp(ctx, turn.Message); text != "" {
					e.autonomousContinuation.HoldThreshold(text)
				}
				return nil, nil
			}
		}
		text := e.autonomousFollowUp(ctx, turn.Message)
		if text == "" {
			return nil, nil
		}
		return []agent.AgentMessage{{Role: "user", User: &agent.UserMessage{Content: text, Timestamp: time.Now().UnixMilli()}}}, nil
	})
}

func (e *AgentSessionEngine) autonomousFollowUp(ctx context.Context, message agent.AssistantMessage) string {
	follow := e.AfterAutonomousTurn(ctx, string(message.StopReason))
	if follow.Kind == core.AutonomousContinue {
		return follow.Text
	}
	return ""
}
