package daemon

import "sync"

const AutonomousQueueKey = "autonomous:continuation"

// AutonomousContinuationGate holds one continuation until descendant work settles.
type AutonomousContinuationGate struct {
	mu             sync.Mutex
	held           string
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
