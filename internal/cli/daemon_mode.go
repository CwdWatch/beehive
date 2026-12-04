package cli

import (
	"context"
	"fmt"
)

// DaemonRuntime abstracts the supervisor entry point for the CLI daemon mode.
type DaemonRuntime interface {
	ResolveDaemonSocketPath(*string) string
	AgentDir() string
	WebServerPort(string) (*uint16, error)
	RunSupervisor(context.Context, string, string) error
	ServeForDaemon(context.Context, string, uint16) error
}

// RunDaemonMode starts the supervisor and returns its process exit code.
func RunDaemonMode(ctx context.Context, socket *string, runtime DaemonRuntime) (int, error) {
	path := runtime.ResolveDaemonSocketPath(socket)
	dir := runtime.AgentDir()
	port, err := runtime.WebServerPort(dir)
	if err != nil {
		return 0, fmt.Errorf("read web server port: %w", err)
	}
	if port != nil {
		go func() { _ = runtime.ServeForDaemon(ctx, path, *port) }()
	}
	if err := runtime.RunSupervisor(ctx, path, dir); err != nil {
		return 0, err
	}
	return 0, nil
}
