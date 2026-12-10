package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/daemon"
)

type headlessSessionKind uint8

const (
	headlessSessionFresh headlessSessionKind = iota
	headlessSessionFork
	headlessSessionOpen
)

type headlessSession struct {
	kind headlessSessionKind
	path string
}

func replacementSessionDir(options *RunOptions) string {
	if options.Session.SessionDir != nil {
		return *options.Session.SessionDir
	}
	if options.Config.SessionDir != nil {
		return *options.Config.SessionDir
	}
	return filepath.Join(options.Config.AgentDir, "sessions")
}

func selectHeadlessSession(options *RunOptions) (headlessSession, error) {
	cwd := options.Config.Cwd
	dir := options.Config.AgentDir
	if options.Session.Fork != nil {
		selector := ExpandTildePath(*options.Session.Fork)
		resolved, err := core.ResolveSessionPath(selector, cwd, dir)
		if err != nil {
			return headlessSession{}, renderSessionSelectorError(err)
		}
		return headlessSession{kind: headlessSessionFork, path: resolved.Path}, nil
	}
	if options.Session.Resume != nil {
		selector := *options.Session.Resume
		resolved, err := core.ResolveSessionPath(selector, cwd, dir)
		if err != nil {
			return headlessSession{}, renderSessionSelectorError(err)
		}
		if resolved.Kind == "Global" {
			return headlessSession{}, fmt.Errorf("session %s belongs to a different project (%s). Pass --fork %s to use it here, or run from that project's directory.", selector, resolved.CWD, selector)
		}
		return headlessSession{kind: headlessSessionOpen, path: resolved.Path}, nil
	}
	if options.Session.ContinueRecent || options.Session.ResumeBare {
		if path := core.FindMostRecentSessionForCWD(dir, cwd); path != nil {
			return headlessSession{kind: headlessSessionOpen, path: *path}, nil
		}
	}
	return headlessSession{kind: headlessSessionFresh}, nil
}

func selectSessionManagerWithLease(options *RunOptions) (*core.SessionManager, *daemon.SessionLease, error) {
	if options.Session.NoSession {
		return core.InMemory(options.Config.Cwd), nil, nil
	}
	dir, cwd := replacementSessionDir(options), options.Config.Cwd
	selected, err := selectHeadlessSession(options)
	if err != nil {
		return nil, nil, err
	}
	switch selected.kind {
	case headlessSessionFork:
		manager, err := core.ForkFrom(selected.path, cwd, dir)
		if err != nil {
			return nil, nil, err
		}
		if err := registerHeadlessSessionDir(manager, options.Config.AgentDir, dir); err != nil {
			return nil, nil, err
		}
		manager, lease := leaseFreshSessionManager(manager, options.Config.AgentDir)
		return manager, lease, nil
	case headlessSessionOpen:
		lease, err := sessionOpenGuard(options, selected.path)
		if err != nil {
			return nil, nil, err
		}
		openedCWD, err := storedSessionCWD(selected.path, cwd, options.Session.CwdFromFlag)
		if err != nil {
			if lease != nil {
				lease.Release()
			}
			return nil, nil, err
		}
		return core.OpenSession(openedCWD, dir, selected.path), lease, nil
	case headlessSessionFresh:
		manager := core.Persisted(cwd, dir)
		if err := registerHeadlessSessionDir(manager, options.Config.AgentDir, dir); err != nil {
			return nil, nil, err
		}
		manager, lease := leaseFreshSessionManager(manager, options.Config.AgentDir)
		return manager, lease, nil
	}
	return nil, nil, fmt.Errorf("unknown headless session selection")
}

func leaseFreshSessionManager(manager *core.SessionManager, agentDir string) (*core.SessionManager, *daemon.SessionLease) {
	path := manager.GetSessionFile()
	if path == nil {
		return manager, nil
	}
	lease, err := daemon.AcquireRuntimeSessionLease(*path, agentDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "beehive: could not lease the fresh session file: %v\n", err)
		return manager, nil
	}
	return manager, lease
}

func sessionOpenGuard(options *RunOptions, sessionPath string) (*daemon.SessionLease, error) {
	socket := ResolveSocketPath(options.DaemonSocket)
	if client, err := ConnectDaemonProbe(socket); err == nil {
		response, requestErr := client.Request(map[string]any{"type": "list", "all": nil, "cwd": nil, "sessionDir": nil})
		_ = client.Close()
		if requestErr != nil {
			return nil, fmt.Errorf("could not check active sessions: %w", requestErr)
		}
		var result struct {
			Success bool    `json:"success"`
			Error   *string `json:"error"`
			Data    struct {
				Sessions []map[string]any `json:"sessions"`
			} `json:"data"`
		}
		if err := json.Unmarshal(response, &result); err != nil {
			return nil, fmt.Errorf("invalid active-session response: %w", err)
		}
		if !result.Success {
			if result.Error != nil {
				return nil, fmt.Errorf("could not check active sessions: %s", *result.Error)
			}
			return nil, fmt.Errorf("could not check active sessions")
		}
		for _, row := range result.Data.Sessions {
			file, _ := row["sessionFile"].(string)
			if file == "" {
				file, _ = row["sessionPath"].(string)
			}
			if file != "" && daemon.CanonicalSessionPath(file) == daemon.CanonicalSessionPath(sessionPath) {
				activeID, _ := row["activeSessionId"].(string)
				if activeID == "" {
					activeID, _ = row["id"].(string)
				}
				if activeID == "" {
					activeID = "unknown session"
				}
				return nil, fmt.Errorf("Session is already active in %s: %s", activeID, sessionPath)
			}
		}
	}
	lease, err := daemon.AcquireRuntimeSessionLease(sessionPath, options.Config.AgentDir)
	if err == nil {
		return lease, nil
	}
	var active *daemon.SessionAlreadyActiveError
	if errors.As(err, &active) {
		return nil, fmt.Errorf("%s", daemon.RefusalMessage(daemon.HoldIdentity{PID: active.HolderPID, ActiveSessionID: active.ActiveSessionID}, sessionPath))
	}
	return nil, fmt.Errorf("could not verify the session file is not held: %w", err)
}

func storedSessionCWD(path, fallback string, explicitOverride bool) (string, error) {
	cwd := fallback
	if !explicitOverride {
		if header, ok := core.ReadSessionHeader(path); ok && header.CWD != "" {
			cwd = header.CWD
		}
	}
	if _, err := os.Stat(cwd); err != nil {
		return "", fmt.Errorf("stored session working directory does not exist: %s\nSession file: %s\nCurrent working directory: %s", cwd, path, fallback)
	}
	return cwd, nil
}

func renderSessionSelectorError(err error) error {
	selectorErr, ok := err.(*core.SessionSelectorError)
	if !ok {
		return err
	}
	return fmt.Errorf("%s.%s\nOpen beehive and press left-arrow to browse sessions.", selectorErr.Message(), selectorErr.Suggestion())
}

func registerHeadlessSessionDir(manager *core.SessionManager, home, dir string) error {
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		return err
	}
	return store.RegisterSessionDir(context.Background(), manager.SessionID(), dir)
}
