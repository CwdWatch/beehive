package daemon

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// InstallSignalDrain owns SIGTERM/SIGINT until context shutdown. The first signal
// asks the supervisor to drain; a later signal bypasses teardown if it is stuck.
func (s *Supervisor) InstallSignalDrain(ctx context.Context) {
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(ch)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ch:
			if !s.beginSignalDrain(ctx) {
				s.logLine("received shutdown signal while already shutting down; forcing exit")
				os.Exit(0)
			}
		}
	}
}
