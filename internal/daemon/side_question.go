package daemon

import (
	"context"
	"sync"
)

type SideQuestionRun struct {
	ClientID string
	cancel   context.CancelFunc
}

// SideQuestionManager owns concurrent question lifetimes and rejects new runs during shutdown.
type SideQuestionManager struct {
	mu      sync.Mutex
	runs    map[string]SideQuestionRun
	closing bool
}

func (m *SideQuestionManager) Start(id, client string) (context.Context, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return nil, false
	}
	if m.runs == nil {
		m.runs = make(map[string]SideQuestionRun)
	}
	if _, exists := m.runs[id]; exists {
		return nil, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.runs[id] = SideQuestionRun{ClientID: client, cancel: cancel}
	return ctx, true
}
func (m *SideQuestionManager) Abort(id, client string) bool {
	m.mu.Lock()
	run, ok := m.runs[id]
	if ok && run.ClientID == client {
		delete(m.runs, id)
	} else {
		ok = false
	}
	m.mu.Unlock()
	if ok {
		run.cancel()
	}
	return ok
}
func (m *SideQuestionManager) Finish(id string) {
	m.mu.Lock()
	run, ok := m.runs[id]
	delete(m.runs, id)
	m.mu.Unlock()
	if ok {
		run.cancel()
	}
}
func (m *SideQuestionManager) Close() {
	m.mu.Lock()
	m.closing = true
	runs := m.runs
	m.runs = make(map[string]SideQuestionRun)
	m.mu.Unlock()
	for _, run := range runs {
		run.cancel()
	}
}
