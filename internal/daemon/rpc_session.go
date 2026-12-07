package daemon

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// RPCEngineHandle contains the assembled engine and resources owned by one RPC session.
type RPCEngineHandle struct {
	Engine         *core.SessionEngine
	Model          types.Model
	APIKey         *string
	ProviderTarget *core.ProviderTargetSlot
	BashWake       chan struct{}
	SessionLease   *SessionLease
}

// RPCEngineRequest describes one whole-session assembly operation.
type RPCEngineRequest struct {
	Kind          string
	ParentSession *string
	CWD           *string
	SessionPath   string
	ReuseLease    bool
	ReadyGate     *core.KernelReadyGate
}

// RPCEngineFactory builds a replacement engine after the live turn settles.
type RPCEngineFactory func(context.Context, RPCEngineRequest) (*RPCEngineHandle, error)

// RPCSession owns the live engine for one RPC connection.
type RPCSession struct {
	mu        sync.RWMutex
	handle    *RPCEngineHandle
	writer    *LineWriter
	factory   RPCEngineFactory
	sub       *agent.Subscription
	pendingMu sync.Mutex
	pending   *[]any
	replaceMu sync.Mutex
	admission sync.RWMutex
	epoch     atomic.Uint64
	replacing atomic.Bool
	shutdown  context.Context
	cancel    context.CancelFunc
}

// NewRPCSession adopts the initial engine and subscribes its loop events.
func NewRPCSession(handle *RPCEngineHandle, factory RPCEngineFactory, writer *LineWriter) *RPCSession {
	ctx, cancel := context.WithCancel(context.Background())
	s := &RPCSession{handle: handle, factory: factory, writer: writer, shutdown: ctx, cancel: cancel}
	s.resubscribe(handle)
	return s
}

func (s *RPCSession) Handle() *RPCEngineHandle { s.mu.RLock(); defer s.mu.RUnlock(); return s.handle }

// HandleLease keeps the live handle published and its engine undisposed until release is called.
func (s *RPCSession) HandleLease() (*RPCEngineHandle, func()) {
	s.mu.RLock()
	return s.handle, s.mu.RUnlock
}

// HandleMutLease keeps the published handle exclusively locked until release is called.
func (s *RPCSession) HandleMutLease() (*RPCEngineHandle, func()) {
	s.mu.Lock()
	return s.handle, s.mu.Unlock
}
func (s *RPCSession) SetPromptResponsePending(pending bool) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	if pending && s.pending == nil {
		frames := make([]any, 0)
		s.pending = &frames
	}
}
func (s *RPCSession) FlushConnectionEvents() {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	if s.pending == nil {
		return
	}
	for _, frame := range *s.pending {
		s.writer.Write(frame)
	}
	s.pending = nil
}
func (s *RPCSession) WriteConnectionOutput(frame any) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	if s.pending != nil {
		*s.pending = append(*s.pending, frame)
	} else {
		s.writer.Write(frame)
	}
}
func (s *RPCSession) PumpGeneration() uint64 { return s.epoch.Load() }
func (s *RPCSession) IsReplacing() bool      { return s.replacing.Load() }
func (s *RPCSession) EngineIsLive(engine *core.SessionEngine) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.handle != nil && s.handle.Engine == engine
}
func (s *RPCSession) RetirePumps() { s.epoch.Add(1) }

// AdmissionLease protects queue mutations (steer/follow-up) from a whole-session swap.
func (s *RPCSession) AdmissionLease() func()   { s.admission.RLock(); return s.admission.RUnlock }
func (s *RPCSession) ReplacementLease() func() { s.replaceMu.Lock(); return s.replaceMu.Unlock }
func (s *RPCSession) FireShutdown()            { s.cancel() }
func (s *RPCSession) ShutdownFired() bool      { return s.shutdown.Err() != nil }

func (s *RPCSession) resubscribe(handle *RPCEngineHandle) {
	if handle == nil || handle.Engine == nil || handle.Engine.Session == nil || handle.Engine.Session.Agent == nil {
		return
	}
	s.sub = handle.Engine.Session.Agent.Subscribe(func(event agent.AgentEvent, _ agent.AbortSignal) error {
		if value := core.AgentEventJSON(event); value != nil {
			s.WriteConnectionOutput(value)
		}
		return nil
	})
}

// Replace serializes complete session replacement operations.
func (s *RPCSession) Replace(ctx context.Context, request RPCEngineRequest) error {
	s.replaceMu.Lock()
	defer s.replaceMu.Unlock()
	return s.ReplaceLocked(ctx, request)
}

// ReplaceLocked replaces the engine while the caller holds ReplacementLease.
func (s *RPCSession) ReplaceLocked(ctx context.Context, request RPCEngineRequest) error {
	if s.factory == nil {
		return errors.New("Session switching is not wired for this RPC transport")
	}
	if s.shutdown.Err() != nil {
		return errors.New("A signal exit is in progress")
	}
	s.replacing.Store(true)
	defer s.replacing.Store(false)
	s.epoch.Add(1)
	s.mu.RLock()
	live := s.handle
	s.mu.RUnlock()
	if live == nil || live.Engine == nil || live.Engine.Session == nil || live.Engine.Session.Agent == nil {
		return errors.New("RPC session has no live engine")
	}
	agentLoop := live.Engine.Session.Agent
	// Fence prompts and queue mutations until the new engine is published.
	s.admission.Lock()
	defer s.admission.Unlock()
	settleCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.shutdown, cancel)
	releaseAdmission, err := agentLoop.ReserveIdle(settleCtx)
	stop()
	cancel()
	if err != nil {
		if s.shutdown.Err() != nil {
			return errors.New("A signal exit is in progress")
		}
		return err
	}
	defer releaseAdmission()
	if s.shutdown.Err() != nil {
		return errors.New("A signal exit is in progress")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Reopening the same file transfers the active lease and waits for the old kernel teardown.
	var adoptedLease *SessionLease
	var disposed chan struct{}
	if request.Kind == "open" && live.SessionLease != nil && CanonicalSessionPath(request.SessionPath) == live.SessionLease.SessionPath {
		adoptedLease = live.SessionLease
		request.ReuseLease = true
		disposed = make(chan struct{})
		gate := core.KernelReadyGate(func() <-chan struct{} { return disposed })
		request.ReadyGate = &gate
	}
	buildCtx, buildCancel := context.WithCancel(ctx)
	stop = context.AfterFunc(s.shutdown, buildCancel)
	replacement, buildErr := s.factory(buildCtx, request)
	stop()
	buildCancel()
	published := false
	defer func() {
		if published || replacement == nil {
			return
		}
		if replacement.Engine != nil && replacement.Engine.Provisioner != nil {
			replacement.Engine.Provisioner.Dispose(nil)
		}
		if replacement.SessionLease != nil && replacement.SessionLease != live.SessionLease {
			replacement.SessionLease.Release()
		}
	}()
	if buildErr != nil || replacement == nil {
		if buildErr != nil {
			return buildErr
		}
		return errors.New("engine factory returned no handle")
	}
	if replacement.Engine == nil || replacement.Engine.Session == nil || replacement.Engine.Session.Agent == nil {
		return errors.New("engine factory returned an incomplete handle")
	}
	if s.shutdown.Err() != nil {
		return errors.New("A signal exit is in progress")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if agentLoop.State().IsStreaming {
		agentLoop.Abort()
		_ = agentLoop.WaitForIdle(ctx)
	}
	newSub := replacement.Engine.Session.Agent.Subscribe(func(event agent.AgentEvent, _ agent.AbortSignal) error {
		if value := core.AgentEventJSON(event); value != nil {
			s.WriteConnectionOutput(value)
		}
		return nil
	})
	oldSub := s.sub
	disposeCtx, disposeCancel := context.WithCancel(ctx)
	stop = context.AfterFunc(s.shutdown, disposeCancel)
	disposeErr := live.Engine.DisposeKernel(disposeCtx)
	stop()
	disposeCancel()
	if disposeErr != nil {
		newSub.Unsubscribe()
		return disposeErr
	}
	if oldSub != nil {
		oldSub.Unsubscribe()
	}
	if disposed != nil {
		close(disposed)
	}
	if adoptedLease != nil {
		replacement.SessionLease = adoptedLease
		live.SessionLease = nil
	} else if live.SessionLease != replacement.SessionLease {
		releaseRPCEngineSessionLease(live)
	}
	s.handle = replacement
	s.sub = newSub
	published = true
	select {
	case live.BashWake <- struct{}{}:
	default:
	}
	return nil
}

func releaseRPCEngineSessionLease(handle *RPCEngineHandle) {
	if handle != nil && handle.SessionLease != nil {
		handle.SessionLease.Release()
	}
}

// Dispose settles the active turn before unsubscribing and disposing its kernel.
func (s *RPCSession) Dispose(ctx context.Context) error {
	s.epoch.Add(1)
	handle, releaseHandle := s.HandleLease()
	defer releaseHandle()
	if handle == nil {
		return nil
	}
	defer releaseRPCEngineSessionLease(handle)
	sub := s.sub
	if handle.Engine == nil || handle.Engine.Session == nil || handle.Engine.Session.Agent == nil {
		if sub != nil {
			sub.Unsubscribe()
		}
		return nil
	}
	if err := handle.Engine.Session.Agent.WaitForIdle(ctx); err != nil {
		return err
	}
	if sub != nil {
		sub.Unsubscribe()
	}
	return handle.Engine.DisposeKernel(ctx)
}
