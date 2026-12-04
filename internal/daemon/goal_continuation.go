package daemon

import "sync"

// GoalContinuationGate delays goal work until queued input, descendants, and shells settle.
type GoalContinuationGate struct {
	mu                  sync.Mutex
	inputQueued         bool
	outstandingChildren uint64
	backgroundBash      uint64
	held                *GoalTurnEndWork
	admit               func(GoalTurnEndWork)
	purge               func()
}

// GoalTurnEndWork is either a continuation or a budget-limit steering item.
type GoalTurnEndWork struct {
	Text        string
	BudgetLimit bool
}

// SetCallbacks installs queue admission and purge behavior.
func (g *GoalContinuationGate) SetCallbacks(admit func(GoalTurnEndWork), purge func()) {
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

// Deliver admits work immediately when all settle gates pass; otherwise retains it.
func (g *GoalContinuationGate) Deliver(work GoalTurnEndWork) bool {
	g.mu.Lock()
	if g.inputQueued || g.outstandingChildren > 0 || g.backgroundBash > 0 {
		copy := work
		g.held = &copy
		g.mu.Unlock()
		return false
	}
	admit := g.admit
	g.mu.Unlock()
	if admit != nil {
		admit(work)
	}
	return true
}

// RetryHeld admits the held item after its gates pass.
func (g *GoalContinuationGate) RetryHeld() bool {
	g.mu.Lock()
	if g.held == nil || g.inputQueued || g.outstandingChildren > 0 || g.backgroundBash > 0 {
		g.mu.Unlock()
		return false
	}
	work := *g.held
	g.held = nil
	admit := g.admit
	g.mu.Unlock()
	if admit != nil {
		admit(work)
	}
	return true
}

// SettledPassivationGates reports if no owned asynchronous work can be lost on worker stop.
func (g *GoalContinuationGate) SettledPassivationGates() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.inputQueued && g.outstandingChildren == 0 && g.backgroundBash == 0 && g.held == nil
}

// Clear withdraws a held continuation and purges already queued goal rows.
func (g *GoalContinuationGate) Clear() {
	g.mu.Lock()
	g.held = nil
	purge := g.purge
	g.mu.Unlock()
	if purge != nil {
		purge()
	}
}
