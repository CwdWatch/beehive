package daemon

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"time"
)

// DaemonClosingShutdownEvent is the broadcast frame sent before supervisor shutdown.
func DaemonClosingShutdownEvent() json.RawMessage {
	return json.RawMessage(`{"type":"daemon_closing","reason":"shutdown"}`)
}

// ShutdownResident is one worker participating in the terminal stop pass.
type ShutdownResident interface {
	RetireStopped()
	PersistStopTombstone(context.Context) error
	RouteShutdown(context.Context) error
	RetireAfterStop(context.Context, bool)
}

// ShutdownController provides the supervisor operations used during graceful drain.
type ShutdownController interface {
	ShutdownResidents() []ShutdownResident
	LogShutdown(string)
	BroadcastShutdown(json.RawMessage)
	PublishAcceptExit()
	ClearShutdownRegistry()
	NotifyShutdownDone()
}

// ShutdownGates owns the one-owner shutdown and acceptance gates.
type ShutdownGates struct {
	started    atomic.Bool
	shutting   atomic.Bool
	acceptExit atomic.Bool
}

// EnsureShutdownStarted runs one terminal stop pass, independent of the initiating connection.
func (g *ShutdownGates) EnsureShutdownStarted(ctx context.Context, controller ShutdownController) {
	if !g.started.CompareAndSwap(false, true) {
		return
	}
	g.BeginShutdown(ctx, controller)
}

// BeginShutdown persists each stop tombstone before notifying its worker, then retires it.
func (g *ShutdownGates) BeginShutdown(ctx context.Context, controller ShutdownController) {
	g.shutting.Store(true)
	for _, resident := range controller.ShutdownResidents() {
		resident.RetireStopped()
		if err := resident.PersistStopTombstone(ctx); err != nil {
			controller.LogShutdown("stop tombstone could not persist; leaving worker untouched for next boot: " + err.Error())
			continue
		}
		_ = resident.RouteShutdown(ctx)
		resident.RetireAfterStop(ctx, true)
	}
	controller.ClearShutdownRegistry()
	g.acceptExit.Store(true)
	controller.PublishAcceptExit()
	controller.NotifyShutdownDone()
}

// BeginSignalDrain starts the graceful first-signal drain. Later signals and an already
// committed shutdown return false so the signal owner can force-exit.
func (g *ShutdownGates) BeginSignalDrain(controller ShutdownController) bool {
	if g.acceptExit.Load() || !g.shutting.CompareAndSwap(false, true) {
		return false
	}
	controller.LogShutdown("received shutdown signal; entering graceful drain: new client commands refused, running turns settle through routed shutdown")
	controller.BroadcastShutdown(DaemonClosingShutdownEvent())
	go g.EnsureShutdownStarted(context.Background(), controller)
	return true
}

// supervisorShutdownAdapter exposes resident stop operations to the Supervisor state machine.
type supervisorShutdownAdapter interface{ ShutdownController() ShutdownController }

func (s *Supervisor) shutdownAdapter() (ShutdownController, bool) {
	adapter, ok := any(s).(supervisorShutdownAdapter)
	if !ok {
		s.logLine("shutdown operations are unavailable: worker stop adapter is not installed")
		return nil, false
	}
	return adapter.ShutdownController(), true
}

// ensureShutdownStarted is the one-owner terminal stop entry. It does not inherit an
// initiating connection's cancellation context.
func (s *Supervisor) ensureShutdownStarted() {
	if s.shutdownStarted.Swap(true) {
		return
	}
	s.beginShutdown()
}

func (s *Supervisor) beginShutdown() {
	s.shuttingDown.Store(true)
	controller, ok := s.shutdownAdapter()
	if !ok {
		return
	}
	for _, resident := range controller.ShutdownResidents() {
		resident.RetireStopped()
		if err := resident.PersistStopTombstone(context.Background()); err != nil {
			controller.LogShutdown("session worker stop tombstone could not persist; leaving worker untouched for next boot: " + err.Error())
			continue
		}
		_ = resident.RouteShutdown(context.Background())
		resident.RetireAfterStop(context.Background(), true)
	}
	controller.ClearShutdownRegistry()
	s.acceptExit.Store(true)
	controller.PublishAcceptExit()
	controller.NotifyShutdownDone()
}

// beginSignalDrain enters graceful shutdown on the first signal; later signals force-exit.
func (s *Supervisor) beginSignalDrain() bool {
	if s.acceptExit.Load() || s.shuttingDown.Swap(true) {
		return false
	}
	controller, ok := s.shutdownAdapter()
	if !ok {
		return false
	}
	controller.LogShutdown("received shutdown signal; entering graceful drain: new client commands refused, running turns settle through routed shutdown")
	controller.BroadcastShutdown(DaemonClosingShutdownEvent())
	go s.ensureShutdownStarted()
	return true
}

// ShutdownController exposes concrete supervisor residents and broadcast/exit controls.
func (s *Supervisor) ShutdownController() ShutdownController { return s }
func (s *Supervisor) ShutdownResidents() []ShutdownResident {
	residents := s.registry.List()
	out := make([]ShutdownResident, 0, len(residents))
	for _, resident := range residents {
		out = append(out, supervisorShutdownResident{s, resident})
	}
	return out
}
func (s *Supervisor) LogShutdown(message string) { s.logLine(message) }
func (s *Supervisor) BroadcastShutdown(frame json.RawMessage) {
	select {
	case s.events <- frame:
	default:
		s.logLine("shutdown event was dropped because the supervisor event queue is full")
	}
}
func (s *Supervisor) ClearShutdownRegistry() { s.registry.Clear() }
func (s *Supervisor) PublishAcceptExit()     { s.acceptExit.Store(true) }
func (s *Supervisor) NotifyShutdownDone() {
	select {
	case s.shutdownNotify <- struct{}{}:
	default:
	}
}

type supervisorShutdownResident struct {
	supervisor *Supervisor
	resident   *ResidentWorker
}

func (row supervisorShutdownResident) RetireStopped() { row.resident.Transition(RetireStopped) }
func (row supervisorShutdownResident) PersistStopTombstone(ctx context.Context) error {
	return row.supervisor.persistStopTombstoneStop(ctx, row.resident, false)
}
func (row supervisorShutdownResident) RouteShutdown(ctx context.Context) error {
	_, err := row.supervisor.routeCommandTyped(ctx, row.resident, "shutdown", json.RawMessage(`{"daemonShutdown":true}`), time.Duration(RouteTimeoutMS)*time.Millisecond, SupervisorInternal)
	return err
}
func (row supervisorShutdownResident) RetireAfterStop(ctx context.Context, resumable bool) {
	row.supervisor.retireWorkerAfterStop(ctx, row.resident, resumable)
}
