package cli

import (
	"context"
	"fmt"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/daemon"
)

// RunDaemonMode starts the JSONL supervisor used by daemon-backed CLI clients.
func RunDaemonMode(socketPath *string) (int, error) {
	socket := DefaultDaemonSocketPath()
	if socketPath != nil && *socketPath != "" {
		socket = ExpandTildePath(*socketPath)
	}
	agentDir := GetAgentDir()
	supervisor, err := daemon.NewSupervisor(daemon.SupervisorOptions{SocketPath: socket, AgentDir: agentDir})
	if err != nil {
		return 0, fmt.Errorf("create daemon supervisor: %w", err)
	}
	if port := core.CreateSettingsManager(agentDir, agentDir).GetWebServerPort(); port != nil {
		go serveWebForDaemon(socket, *port)
	}
	if err = supervisor.Run(context.Background()); err != nil {
		return 0, fmt.Errorf("run daemon supervisor: %w", err)
	}
	return 0, nil
}
