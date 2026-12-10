package daemon

import (
	"encoding/json"
	"sync"
	"sync/atomic"
)

// GoalContinuationGate delays goal work until queued input, descendants, and shells settle.
type GoalContinuationGate struct {
	mu                  sync.Mutex
	inputQueued         bool
	outstandingChildren uint64
	backgroundBash      uint64
	awaitingChildReply  uint64
	held                *heldGoalContinuation
	admit               func(GoalTurnEndWork) error
	purge               func() error
}

type heldGoalContinuation struct {
	work  GoalTurnEndWork
	admit func(GoalTurnEndWork) error
}

// GoalTurnEndWork is either a continuation or a budget-limit steering item.
type GoalTurnEndWork struct {
	Text          string
	Request       PromptRequest
	GoalUpdate    *json.RawMessage
	BudgetLimit   bool
	PendingHandle *atomic.Bool
	Rollback      func() error
	DeferRollback func()
}

// SetCallbacks installs queue admission and purge behavior.
func (g *GoalContinuationGate) SetCallbacks(admit func(GoalTurnEndWork) error, purge func() error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.admit, g.purge = admit, purge
}

// UpdateWork records current queued input and unsettled child/shell work.
func (g *GoalContinuationGate) UpdateWork(inputQueued bool, children, bash uint64) {
	g.mu.Lock()
	g.inputQueued = inputQueued
	g.outstandingChildren = children
	g.backgroundBash = bash
	g.mu.Unlock()
}

// UpdateAwaitingChildReplies records admitted child tasks that still owe this session a reply.
func (g *GoalContinuationGate) UpdateAwaitingChildReplies(children uint64) {
	g.mu.Lock()
	g.awaitingChildReply = children
	g.mu.Unlock()
}

// Deliver admits work immediately when all settle gates pass; otherwise retains it.
func (g *GoalContinuationGate) Deliver(work GoalTurnEndWork) (bool, error) {
	g.mu.Lock()
	admit := g.admit
	g.mu.Unlock()
	return g.deliver(work, admit)
}

func (g *GoalContinuationGate) deliver(work GoalTurnEndWork, admit func(GoalTurnEndWork) error) (bool, error) {
	g.mu.Lock()
	if g.inputQueued || g.outstandingChildren > 0 || g.awaitingChildReply > 0 || g.backgroundBash > 0 {
		g.held = &heldGoalContinuation{work: work, admit: admit}
		g.mu.Unlock()
		return false, nil
	}
	g.mu.Unlock()
	if admit == nil {
		return false, nil
	}
	if err := admit(work); err != nil {
		return false, err
	}
	return true, nil
}

// RetryHeld admits the held item after its gates pass.
func (g *GoalContinuationGate) RetryHeld() (bool, error) {
	g.mu.Lock()
	if g.held == nil || g.inputQueued || g.outstandingChildren > 0 || g.awaitingChildReply > 0 || g.backgroundBash > 0 {
		g.mu.Unlock()
		return false, nil
	}
	held := *g.held
	g.held = nil
	work, admit := held.work, held.admit
	g.mu.Unlock()
	if admit == nil {
		return false, nil
	}
	if err := admit(work); err != nil {
		return false, err
	}
	return true, nil
}

// SettledPassivationGates reports if no owned asynchronous work can be lost on worker stop.
func (g *GoalContinuationGate) SettledPassivationGates() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.inputQueued && g.outstandingChildren == 0 && g.awaitingChildReply == 0 && g.backgroundBash == 0 && g.held == nil
}

// Clear withdraws a held continuation and purges already queued goal rows.
func (g *GoalContinuationGate) Clear() error {
	g.mu.Lock()
	purge := g.purge
	g.mu.Unlock()
	if purge != nil {
		if err := purge(); err != nil {
			return err
		}
	}
	g.mu.Lock()
	g.held = nil
	g.mu.Unlock()
	return nil
}

// GoalBoundaryDecision records whether a boundary continues or waits for queued work.
type GoalBoundaryDecision uint8

const (
	GoalBoundaryProceed GoalBoundaryDecision = iota
	GoalBoundaryWait
	GoalBoundaryMint
)

// GoalContinuationMachine implements the settled-boundary admission gates.
type GoalContinuationMachine struct {
	mu          sync.Mutex
	closed      bool
	ownsWakeup  bool
	owed        bool
	pending     bool
	inputQueued bool
	childWork   uint64
	bashHandles uint64
}

// SetBoundaryState updates the live conditions observed at each settled boundary.
func (m *GoalContinuationMachine) SetBoundaryState(closed, ownsWakeup, inputQueued bool, childWork, bashHandles uint64) {
	m.mu.Lock()
	m.closed = closed
	m.ownsWakeup = ownsWakeup
	m.inputQueued = inputQueued
	m.childWork = childWork
	m.bashHandles = bashHandles
	m.mu.Unlock()
}

// DecideBoundary refuses minting while input or descendant work owns the next turn.
func (m *GoalContinuationMachine) DecideBoundary() GoalBoundaryDecision {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || !m.ownsWakeup {
		m.owed = false
		return GoalBoundaryProceed
	}
	if m.inputQueued {
		return GoalBoundaryWait
	}
	if m.childWork > 0 || m.bashHandles > 0 {
		m.owed = true
		return GoalBoundaryWait
	}
	if m.pending {
		return GoalBoundaryWait
	}
	return GoalBoundaryMint
}

// ArmMint marks the just-created continuation as pending; only one may be active.
func (m *GoalContinuationMachine) ArmMint() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.pending {
		return false
	}
	m.pending = true
	m.owed = false
	return true
}

// ReleaseMint releases the guard belonging to a delivered or withdrawn continuation.
func (m *GoalContinuationMachine) ReleaseMint() { m.mu.Lock(); m.pending = false; m.mu.Unlock() }

// Owed reports a continuation deferred for child or background-shell work.
func (m *GoalContinuationMachine) Owed() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.owed }
