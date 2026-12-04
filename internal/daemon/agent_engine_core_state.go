package daemon

// CoreSessionState tracks whether the underlying session is built or retired.
type CoreSessionState struct {
	state   coreSessionState
	handles any
}
type coreSessionState uint8

const (
	coreUnbuilt coreSessionState = iota
	coreBuilt
	coreClosed
)

// LiveHandles returns handles only while a session is open.
func (e *AgentSessionEngine) LiveHandles() any {
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	if e.coreState.state != coreBuilt {
		return nil
	}
	return e.coreState.handles
}

// BuiltHandles retains handles while a closed session is awaiting retirement.
func (e *AgentSessionEngine) BuiltHandles() any {
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	if e.coreState.state == coreUnbuilt {
		return nil
	}
	return e.coreState.handles
}

// SessionIsClosed reports the durable closed state.
func (e *AgentSessionEngine) SessionIsClosed() bool {
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	return e.coreState.state == coreClosed
}

// AdoptHandles installs built-session handles without reopening a closed session.
func (e *AgentSessionEngine) AdoptHandles(handles any) {
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	e.coreState.handles = handles
	if e.coreState.state != coreClosed {
		e.coreState.state = coreBuilt
	}
}

// RetireHandles drops handles, preserving closure when already closed.
func (e *AgentSessionEngine) RetireHandles() {
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	e.coreState.handles = nil
	if e.coreState.state != coreClosed {
		e.coreState.state = coreUnbuilt
	}
}

// MarkSessionClosed prevents continuation work and keeps existing handles available.
func (e *AgentSessionEngine) MarkSessionClosed() {
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	e.coreState.state = coreClosed
}

// ClearSessionClosed reopens an existing built session; an unbuilt session remains unbuilt.
func (e *AgentSessionEngine) ClearSessionClosed() {
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	if e.coreState.state == coreClosed {
		if e.coreState.handles != nil {
			e.coreState.state = coreBuilt
		} else {
			e.coreState.state = coreUnbuilt
		}
	}
}
