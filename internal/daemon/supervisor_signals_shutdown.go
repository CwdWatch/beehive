package daemon

import (
	"context"
	"encoding/json"
	"sync/atomic"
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
	g.acceptExit.Store(true)
	controller.PublishAcceptExit()
	controller.NotifyShutdownDone()
}

// BeginSignalDrain starts the graceful first-signal drain. Later signals and an already
// committed shutdown return false so the signal owner can force-exit.
func (g *ShutdownGates) BeginSignalDrain(ctx context.Context, controller ShutdownController, start func(func())) bool {
	if g.acceptExit.Load() || !g.shutting.CompareAndSwap(false, true) {
		return false
	}
	controller.LogShutdown("received shutdown signal; entering graceful drain: new client commands refused, running turns settle through routed shutdown")
	controller.BroadcastShutdown(DaemonClosingShutdownEvent())
	start(func() { g.EnsureShutdownStarted(ctx, controller) })
	return true
}
