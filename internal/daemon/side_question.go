package daemon

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

type SideQuestionRun struct {
	ClientID string
	cancel   context.CancelFunc
	done     chan struct{}
}

// SideQuestionManager owns concurrent question lifetimes and rejects new runs during shutdown.
type SideQuestionManager struct {
	mu      sync.Mutex
	runs    map[string]SideQuestionRun
	closing bool
}

func (m *SideQuestionManager) Start(id, client string) (context.Context, bool) {
	ctx, err := m.StartWithError(id, client, "")
	return ctx, err == nil
}

// StartWithError admits a run atomically and reports the same rejection reason as the Rust worker.
func (m *SideQuestionManager) StartWithError(id, client, activeSessionID string) (context.Context, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return nil, fmt.Errorf("Active session %s is closing", activeSessionID)
	}
	if m.runs == nil {
		m.runs = make(map[string]SideQuestionRun)
	}
	if _, exists := m.runs[id]; exists {
		return nil, fmt.Errorf("Side question already exists: %s", id)
	}
	for _, run := range m.runs {
		if run.ClientID == client {
			return nil, errors.New("A side question is already running for this client and session")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.runs[id] = SideQuestionRun{ClientID: client, cancel: cancel, done: make(chan struct{})}
	return ctx, nil
}
func (m *SideQuestionManager) Abort(id, client string) bool {
	m.mu.Lock()
	run, ok := m.runs[id]
	if !ok || run.ClientID != client {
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
	if ok && run.done != nil {
		close(run.done)
	}
	m.mu.Unlock()
	if ok {
		run.cancel()
	}
}
func (m *SideQuestionManager) Close() {
	m.mu.Lock()
	m.closing = true
	runs := make([]SideQuestionRun, 0, len(m.runs))
	for _, run := range m.runs {
		runs = append(runs, run)
	}
	m.mu.Unlock()
	for _, run := range runs {
		run.cancel()
	}
}

// AbortForClient cancels every side-question run owned by a detaching client.
func (m *SideQuestionManager) AbortForClient(client string) {
	m.mu.Lock()
	runs := make([]SideQuestionRun, 0)
	for _, run := range m.runs {
		if run.ClientID == client {
			runs = append(runs, run)
		}
	}
	m.mu.Unlock()
	for _, run := range runs {
		run.cancel()
	}
}

// AbortAll closes admission and cancels every live side-question without dropping its settlement entry.
func (m *SideQuestionManager) AbortAll() {
	m.abortAllRuns()
}

// AbortAllAndSettle waits for each run to queue its terminal event, up to timeout.
func (m *SideQuestionManager) AbortAllAndSettle(timeout time.Duration) bool {
	runs := m.abortAllRuns()
	if len(runs) == 0 {
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for _, run := range runs {
		select {
		case <-run.done:
		case <-timer.C:
			return false
		}
	}
	return true
}

func (m *SideQuestionManager) abortAllRuns() []SideQuestionRun {
	m.mu.Lock()
	m.closing = true
	runs := make([]SideQuestionRun, 0, len(m.runs))
	for _, run := range m.runs {
		runs = append(runs, run)
	}
	m.mu.Unlock()
	for _, run := range runs {
		run.cancel()
	}
	return runs
}
