package daemon

import (
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// AutonomousBoundaryMirror exposes turn-boundary state without taking the session turn lock.
type AutonomousBoundaryMirror struct {
	TurnBoundary *core.TurnBoundaryRequests
	Agent        *agent.Agent
	Session      *core.SessionEngine
}

// BuiltHandles snapshots the handles needed while a core session is blocked in a turn.
type BuiltHandles struct {
	Goal                    GoalRuntimeHandles
	GoalPersistenceMu       sync.Mutex
	PendingGoalContinuation *atomic.Bool
	TurnAgent               *agent.Agent
	AutonomousBoundary      AutonomousBoundaryMirror
	BackgroundBashProbe     func() int
	KernelRelease           func(context.Context) error
	Session                 *core.SessionEngine
	ProgressNotes           *core.RlmProgressNotes
	PublishedGoalMu         sync.Mutex
	PublishedGoal           *types.GoalState
	opaque                  any
}

// BuiltHandlesOf copies session-owned handles used by callbacks that cannot lock the session.
func BuiltHandlesOf(built *core.SessionEngine) *BuiltHandles {
	if built == nil {
		return nil
	}
	var goal GoalRuntimeHandles
	if built.GoalDriver != nil && built.Session != nil {
		goal = GoalRuntimeHandles{Driver: built.GoalDriver, Session: built.Session.Session}
	}
	handles := &BuiltHandles{Goal: goal, Session: built, ProgressNotes: built.RlmProgressNotes, BackgroundBashProbe: func() int {
		if built.HasBackgroundBash() {
			return 1
		}
		return 0
	}}
	if built.GoalDriver != nil {
		handles.PendingGoalContinuation = built.GoalDriver.PendingContinuationHandle()
		// The restored goal is the baseline, so the first change after a reopen is announced and saved.
		restored := built.GoalDriver.PublishedState()
		handles.PublishedGoal = &restored
	}
	if built.Session != nil {
		handles.TurnAgent = built.Session.Agent
		handles.AutonomousBoundary = AutonomousBoundaryMirror{TurnBoundary: built.TurnBoundary, Agent: built.Session.Agent, Session: built}
	}
	return handles
}

// publishGoal emits only changes under the age-invariant goal projection.
func (h *BuiltHandles) publishGoal(goal *types.GoalState) json.RawMessage {
	if h == nil || goal == nil {
		return nil
	}
	h.PublishedGoalMu.Lock()
	defer h.PublishedGoalMu.Unlock()
	projection := core.GoalUpdateDedupeProjection(*goal)
	if h.PublishedGoal != nil && reflect.DeepEqual(core.GoalUpdateDedupeProjection(*h.PublishedGoal), projection) {
		return nil
	}
	copy := *goal
	h.PublishedGoal = &copy
	payload, err := json.Marshal(goal)
	if err != nil {
		return json.RawMessage("null")
	}
	return payload
}

// CoreSessionState tracks the built/closed state and the callbacks' copied handles.
type CoreSessionState struct {
	state    coreSessionState
	handles  *BuiltHandles
	building bool
}
type coreSessionState uint8

const (
	coreUnbuilt coreSessionState = iota
	coreBuilt
	coreClosed
)

func (e *AgentSessionEngine) publishCoreStateLocked() {
	snapshot := e.coreState
	e.publishedCoreState.Store(&snapshot)
}

// LiveHandles returns the callback handles only while the session is open.
func (e *AgentSessionEngine) LiveHandles() *BuiltHandles {
	state := e.publishedCoreState.Load()
	if state == nil || state.state != coreBuilt || state.building {
		return nil
	}
	return state.handles
}

// BuiltHandles returns retained handles while a closed session awaits retirement.
func (e *AgentSessionEngine) BuiltHandles() *BuiltHandles {
	state := e.publishedCoreState.Load()
	if state == nil || state.state == coreUnbuilt {
		return nil
	}
	return state.handles
}

// SessionIsClosed reports the durable closed state.
func (e *AgentSessionEngine) SessionIsClosed() bool {
	state := e.publishedCoreState.Load()
	return state != nil && state.state == coreClosed
}

// AdoptHandles installs a core-session snapshot without reopening a closed session.
func (e *AgentSessionEngine) AdoptHandles(value any) {
	handles, ok := value.(*BuiltHandles)
	if !ok {
		if built, yes := value.(*core.SessionEngine); yes {
			handles = BuiltHandlesOf(built)
		} else {
			handles = &BuiltHandles{opaque: value}
		}
	}
	e.stateMu.Lock()
	e.coreState.handles = handles
	open := e.coreState.state != coreClosed
	if open {
		e.coreState.state = coreBuilt
	}
	e.publishCoreStateLocked()
	e.stateMu.Unlock()
	if open && handles != nil {
		e.InstallAutonomousContinuationHook(handles.TurnAgent)
		e.installGoalContinuationHooks()
	}
}

// RetireHandles releases all copied session references while preserving closure.
func (e *AgentSessionEngine) RetireHandles() {
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	e.coreState.handles = nil
	if e.coreState.state != coreClosed {
		e.coreState.state = coreUnbuilt
	}
	e.publishCoreStateLocked()
}

// MarkSessionClosed prevents continuation work and keeps handles for abort and summary paths.
func (e *AgentSessionEngine) MarkSessionClosed() {
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	e.coreState.state = coreClosed
	e.publishCoreStateLocked()
}

// ClearSessionClosed reopens retained handles, or returns to unbuilt when none remain.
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
	e.publishCoreStateLocked()
}
