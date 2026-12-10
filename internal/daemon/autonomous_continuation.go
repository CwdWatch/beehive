package daemon

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

const AutonomousContinuationQueueKey = "autonomous:continuation"

var errAutonomousEpochChanged = errors.New("autonomous continuation was superseded")

// AutonomousContinuationGate holds one continuation until descendant work settles.
type AutonomousContinuationGate struct {
	mu             sync.Mutex
	epoch          uint64
	clearing       bool
	held           string
	heldAdmission  func(string, uint64) error
	heldMessage    agent.AssistantMessage
	awaitsWork     bool
	inflight       bool
	backgroundBash func() int
	admit          func(string, uint64) error
	purge          func() error
}

// SetHooks configures worker-owned queue admission and cancellation callbacks.
func (g *AutonomousContinuationGate) SetHooks(admit func(string, uint64) error, purge func() error) {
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
	g.held, g.heldAdmission, g.awaitsWork = text, g.admit, true
	blocked := g.backgroundBash != nil && g.backgroundBash() > 0
	g.mu.Unlock()
	if blocked {
		return false
	}
	return g.WorkSettled()
}

// WorkSettled releases a held continuation once no background work remains.
func (g *AutonomousContinuationGate) WorkSettled() bool {
	g.mu.Lock()
	blocked := g.backgroundBash != nil && g.backgroundBash() > 0
	g.mu.Unlock()
	if blocked {
		return false
	}
	_, text, admit, epoch, ok := g.takeOwed()
	if !ok {
		return false
	}
	var err error
	if admit != nil {
		err = admit(text, epoch)
	}
	g.finishOwed(epoch, err == nil)
	if err != nil {
		log.Printf("autonomous continuation admission failed: %v", err)
		return false
	}
	return true
}

func (g *AutonomousContinuationGate) holdRLM(message agent.AssistantMessage, admit func(string, uint64) error) {
	g.mu.Lock()
	g.heldMessage, g.heldAdmission, g.awaitsWork = message, admit, true
	g.mu.Unlock()
}

func (g *AutonomousContinuationGate) holdThreshold(text string, admit func(string, uint64) error) {
	g.mu.Lock()
	g.held, g.heldAdmission, g.awaitsWork = text, admit, true
	g.mu.Unlock()
}

func (g *AutonomousContinuationGate) takeOwed() (agent.AssistantMessage, string, func(string, uint64) error, uint64, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.awaitsWork || g.inflight {
		return agent.AssistantMessage{}, "", nil, 0, false
	}
	g.inflight = true
	return g.heldMessage, g.held, g.heldAdmission, g.epoch, true
}

func (g *AutonomousContinuationGate) finishOwed(epoch uint64, success bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.inflight = false
	if success && g.epoch == epoch {
		g.heldMessage, g.held, g.heldAdmission, g.awaitsWork = agent.AssistantMessage{}, "", nil, false
	}
}

func (g *AutonomousContinuationGate) rememberOwedText(text string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.awaitsWork {
		g.held = text
	}
}

func (g *AutonomousContinuationGate) currentEpoch() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.epoch
}

func (g *AutonomousContinuationGate) validEpoch(epoch uint64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.clearing && g.epoch == epoch
}

// Clear withdraws held work and purges any already queued continuation.
func (g *AutonomousContinuationGate) Clear() error {
	g.mu.Lock()
	if g.clearing {
		g.mu.Unlock()
		return errors.New("autonomous purge is already in progress")
	}
	g.epoch++
	g.clearing = true
	purge := g.purge
	g.mu.Unlock()
	var err error
	if purge != nil {
		err = purge()
	}
	g.mu.Lock()
	g.clearing = false
	if err == nil {
		g.held, g.heldAdmission, g.awaitsWork = "", nil, false
	}
	g.mu.Unlock()
	return err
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
	callbacks := e.WorkerCallbacks()
	originAdmission := func(text string, epoch uint64) error {
		if callbacks.AutonomousAdmission != nil {
			return callbacks.AutonomousAdmission(text, epoch)
		}
		if !e.autonomousContinuation.validEpoch(epoch) {
			return errAutonomousEpochChanged
		}
		a.FollowUp(agent.AgentMessageBatch{Messages: []agent.AgentMessage{autonomousContinuationRow(text)}})
		return nil
	}
	e.autonomousContinuation.SetHooks(originAdmission, func() error {
		if callbacks.AutonomousQueuePurge != nil {
			if err := callbacks.AutonomousQueuePurge(); err != nil {
				return err
			}
		}
		a.RemoveQueuedMessages(func(message agent.AgentMessage) bool {
			if message.User == nil {
				return false
			}
			content, ok := message.User.Content.(string)
			return ok && (strings.HasPrefix(content, "[autonomous-continuation]") || strings.HasPrefix(content, "[autonomous-continuation: gate-failed]"))
		})
		return nil
	})
	a.SetContinuationHook(func(ctx context.Context, turn agent.ShouldStopAfterTurnContext, signal agent.AbortSignal) ([]agent.AgentMessage, error) {
		if callbacks.SessionValid != nil {
			if err := callbacks.SessionValid(); err != nil {
				return nil, err
			}
		}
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
			e.autonomousContinuation.holdRLM(turn.Message, originAdmission)
			// Settlement may have already retried before the hold was recorded.
			e.RetryOwedAutonomousContinuation(ctx)
			return nil, nil
		}
		if e.autonomousContinuation.Held() {
			e.RetryOwedAutonomousContinuation(ctx)
			return nil, nil
		}
		if handles.AutonomousBoundary.Session != nil && handles.AutonomousBoundary.Session.Session != nil {
			if model, err := e.SessionModel(); err == nil && handles.AutonomousBoundary.Session.Session.AutoCompactionDue(model) {
				if text := e.autonomousFollowUp(ctx, turn.Message); text != "" {
					e.autonomousContinuation.holdThreshold(text, originAdmission)
				}
				return nil, nil
			}
		}
		text := e.autonomousFollowUp(ctx, turn.Message)
		if text == "" {
			return nil, nil
		}
		return []agent.AgentMessage{autonomousContinuationRow(text)}, nil
	})
}

// RetryOwedAutonomousContinuation delivers a deferred continuation after children or shells settle.
func (e *AgentSessionEngine) RetryOwedAutonomousContinuation(ctx context.Context) bool {
	if e.SessionIsClosed() {
		return false
	}
	handles := e.LiveHandles()
	if handles == nil || handles.TurnAgent == nil || handles.TurnAgent.HasQueuedMessages() || e.HasRunningSubagents() || handles.BackgroundBashProbe != nil && handles.BackgroundBashProbe() > 0 {
		return false
	}
	if handles.Session != nil && handles.Session.GoalOwnsContinuationWakeup() {
		return false
	}
	message, text, admit, epoch, ok := e.autonomousContinuation.takeOwed()
	if !ok {
		return false
	}
	if text == "" {
		text = e.autonomousFollowUp(ctx, message)
		e.autonomousContinuation.rememberOwedText(text)
	}
	if text == "" {
		e.autonomousContinuation.finishOwed(epoch, true)
		return false
	}
	var err error
	if admit != nil {
		err = admit(text, epoch)
	}
	e.autonomousContinuation.finishOwed(epoch, err == nil)
	if err != nil {
		if errors.Is(err, errEngineSessionReplaced) {
			return false
		}
		log.Printf("autonomous continuation admission failed; retrying: %v", err)
		if e.autonomousContinuation.Held() {
			time.AfterFunc(turnCheckpointRetryDelay, func() { e.RetryOwedAutonomousContinuation(context.Background()) })
		}
		return false
	}
	return true
}

func autonomousContinuationRow(text string) agent.AgentMessage {
	return core.AutonomousContinuationLoopRow(text, uint64(time.Now().UnixMilli()))
}

func (e *AgentSessionEngine) autonomousFollowUp(ctx context.Context, message agent.AssistantMessage) string {
	follow := e.AfterAutonomousTurn(ctx, string(message.StopReason))
	if follow.Kind == core.AutonomousContinue {
		return follow.Text
	}
	return ""
}
