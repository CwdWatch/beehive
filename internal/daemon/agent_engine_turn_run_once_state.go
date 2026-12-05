package daemon

import (
	"context"
	"sync"

	"github.com/csmoke66/beehive/internal/agent"
)

type runOnceSeatState struct {
	mu      sync.Mutex
	seats   int
	parked  int
	changed chan struct{}
}

var runOnceSeatRegistry = struct {
	sync.Mutex
	states map[*agent.Agent]*runOnceSeatEntry
}{states: make(map[*agent.Agent]*runOnceSeatEntry)}

type runOnceSeatEntry struct {
	state      *runOnceSeatState
	references int
}

func acquireRunOnceSeatState(loop *agent.Agent) (*runOnceSeatState, func()) {
	runOnceSeatRegistry.Lock()
	entry := runOnceSeatRegistry.states[loop]
	if entry == nil {
		entry = &runOnceSeatEntry{state: &runOnceSeatState{changed: make(chan struct{})}}
		runOnceSeatRegistry.states[loop] = entry
	}
	entry.references++
	runOnceSeatRegistry.Unlock()
	var once sync.Once
	return entry.state, func() {
		once.Do(func() {
			runOnceSeatRegistry.Lock()
			entry.references--
			if entry.references == 0 {
				delete(runOnceSeatRegistry.states, loop)
			}
			runOnceSeatRegistry.Unlock()
		})
	}
}

func (s *runOnceSeatState) signalLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *runOnceSeatState) enter() func() {
	s.mu.Lock()
	s.seats++
	s.signalLocked()
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			s.seats--
			s.signalLocked()
			s.mu.Unlock()
		})
	}
}

func (s *runOnceSeatState) setParked(parked bool) {
	s.mu.Lock()
	if parked {
		s.parked++
	} else {
		s.parked--
	}
	s.signalLocked()
	s.mu.Unlock()
}

func (s *runOnceSeatState) waitUntilOnlyParked(ctx context.Context) error {
	for {
		s.mu.Lock()
		if s.seats-s.parked == 0 {
			s.mu.Unlock()
			return nil
		}
		changed := s.changed
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}
