package daemon

import (
	"context"
	"fmt"
	"os/signal"
	"syscall"
)

// RunMain dispatches the bh-daemon command modes. workerRun is the worker loop supplied by the worker runtime.
func RunMain(ctx context.Context, args []string, workerRun func() error) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: bh-daemon <supervisor|worker> [options]")
	}
	switch args[0] {
	case "worker":
		if len(args) != 1 {
			return fmt.Errorf("unknown worker option: %s", args[1])
		}
		if workerRun == nil {
			return fmt.Errorf("worker runtime is unavailable")
		}
		return workerRun()
	case "supervisor":
		options := SupervisorOptions{SocketPath: DefaultDaemonSocketPath()}
		var err error
		options.AgentDir, err = AgentDir()
		if err != nil {
			return err
		}
		for i := 1; i < len(args); i++ {
			switch args[i] {
			case "--socket":
				i++
				if i >= len(args) {
					return fmt.Errorf("missing value for --socket")
				}
				options.SocketPath = args[i]
			case "--agent-dir":
				i++
				if i >= len(args) {
					return fmt.Errorf("missing value for --agent-dir")
				}
				options.AgentDir = args[i]
			default:
				return fmt.Errorf("unknown supervisor option: %s", args[i])
			}
		}
		runCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		supervisor, err := NewSupervisor(options)
		if err != nil {
			return err
		}
		return supervisor.Run(runCtx)
	default:
		return fmt.Errorf("unknown command: %s (expected supervisor|worker)", args[0])
	}
}
