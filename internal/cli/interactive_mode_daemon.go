package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/daemon"
	"github.com/csmoke66/beehive/internal/types"
)

const (
	daemonStartupTimeout    = 30 * time.Second
	daemonStartupTimeoutEnv = "BEEHIVE_DAEMON_STARTUP_TIMEOUT_MS"
	daemonShutdownWait      = 5 * time.Second
	daemonProbeInterval     = time.Millisecond
)

type daemonProbeStatus uint8

const (
	daemonAbsent daemonProbeStatus = iota
	daemonCurrent
	daemonStale
)

type daemonProbeResult struct {
	status daemonProbeStatus
	client *DaemonClient
}

func probeDaemon(socket string) daemonProbeResult {
	client, err := ConnectDaemonProbe(socket)
	if err != nil {
		return daemonProbeResult{status: daemonAbsent}
	}
	hello, err := client.WaitForHello(daemonHelloTimeout)
	if err != nil {
		_ = client.Close()
		return daemonProbeResult{status: daemonAbsent}
	}
	var info struct {
		Protocol types.DaemonProtocolInfo `json:"protocol"`
		SchemaID string                   `json:"schemaId"`
	}
	if json.Unmarshal(hello, &info) == nil && info.Protocol.Version == types.DaemonProtocolVersion && info.SchemaID == types.DaemonSchemaID {
		_ = client.Close()
		return daemonProbeResult{status: daemonCurrent}
	}
	return daemonProbeResult{status: daemonStale, client: client}
}

func EnsureDaemonRunning(ctx context.Context, socket, cwd string) error {
	switch result := probeDaemon(socket); result.status {
	case daemonCurrent:
		return nil
	case daemonStale:
		if err := shutdownStaleDaemon(result.client, socket); err != nil {
			return err
		}
	case daemonAbsent:
	}
	if err := os.MkdirAll(filepath.Dir(socket), 0700); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve the beehive executable: %w", err)
	}
	return ensureDaemonRunningWith(ctx, exe, socket, cwd)
}

func ensureDaemonRunningWith(ctx context.Context, exe, socket, cwd string) error {
	switch result := probeDaemon(socket); result.status {
	case daemonCurrent:
		return nil
	case daemonStale:
		_ = result.client.Close()
	case daemonAbsent:
	}
	if err := spawnSupervisorDetached(exe, socket, cwd); err != nil {
		return err
	}
	timeout := daemonStartupTimeout
	if raw, ok := os.LookupEnv(daemonStartupTimeoutEnv); ok {
		if milliseconds, err := strconv.ParseUint(raw, 10, 64); err == nil {
			maxMilliseconds := uint64((1<<63 - 1) / int64(time.Millisecond))
			if milliseconds > maxMilliseconds {
				timeout = time.Duration(1<<63 - 1)
			} else {
				timeout = time.Duration(milliseconds) * time.Millisecond
			}
		}
	}
	deadline := time.Now().Add(timeout)
	for {
		if probeDaemon(socket).status == daemonCurrent {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("Timed out waiting for the Beehive daemon to start on %s. Run: beehive shutdown --force, then retry the original command.", socket)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(daemonProbeInterval):
		}
	}
}

func shutdownStaleDaemon(client *DaemonClient, socket string) error {
	response, err := daemonRequest(client, map[string]any{"type": "list"})
	busy := true
	if err == nil {
		var data struct {
			Sessions []struct {
				IsSessionActive bool `json:"isSessionActive"`
			} `json:"sessions"`
		}
		if json.Unmarshal(response.Data, &data) == nil && data.Sessions != nil {
			busy = false
			for _, session := range data.Sessions {
				if session.IsSessionActive {
					busy = true
					break
				}
			}
		}
	}
	_ = client.Close()
	if busy {
		return fmt.Errorf("An incompatible Beehive daemon is running on %s.\n\nRun:\n  beehive shutdown --force\n\nThen retry the original command (the running daemon has active work).", socket)
	}
	if client, err := ConnectDaemonProbe(socket); err == nil {
		_, _ = daemonRequest(client, map[string]any{"type": "shutdown"})
		_ = client.Close()
	}
	waitForSocketGone(socket)
	return nil
}

func waitForSocketGone(socket string) bool {
	deadline := time.Now().Add(daemonShutdownWait)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		conn, err := types.ConnectTransport(ctx, socket)
		cancel()
		if err != nil {
			return true
		}
		_ = conn.Close()
		time.Sleep(25 * time.Millisecond)
	}
	return false
}

func spawnSupervisorDetached(exe, socket, cwd string) error {
	cmd := exec.Command(exe, "--mode", "daemon", "--daemon-socket", socket)
	cmd.Dir = cwd
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	core.SetNewSession(cmd)
	cmd.Env = make([]string, 0, len(os.Environ()))
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case daemon.WorkerRoleEnv, daemon.WorkerTokenEnv, daemon.WorkerInstanceIDEnv,
			daemon.WorkerActiveSessionIDEnv, daemon.WorkerCwdEnv, daemon.WorkerSupervisorSocketEnv,
			daemon.WorkerRecoveryJournalEnv, daemon.WorkerScriptEnv, daemon.WorkerSocketEnv,
			daemon.WorkerTelemetryDisabledEnv, "BEEHIVE_INTERNAL_SESSION_LEASE_OWNER_ID",
			"BEEHIVE_INTERNAL_ORPHAN_PROCESS_JOURNAL":
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("spawn the Beehive daemon on %s: %w", socket, err)
	}
	if err := cmd.Process.Release(); err != nil {
		return fmt.Errorf("detach the Beehive daemon on %s: %w", socket, err)
	}
	return nil
}
