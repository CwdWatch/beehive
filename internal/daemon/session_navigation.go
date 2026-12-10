package daemon

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

// preparedReplacement is a validated session file and its selected working directory.
type preparedReplacement struct {
	File  *SessionFile
	CWD   *string
	Lease *SessionLease
	// sourceStore is an identity token for a fork prepared from a live session.
	sourceStore *SessionFile
}

// sessionNavigation prepares session replacements before callers retire their current runtime.
type sessionNavigation struct {
	SessionDir, CurrentCWD       string
	RLMDepth                     uint64
	AgentDir, CurrentSessionPath string
	CurrentLease                 *SessionLease
	replacement                  sync.Mutex
}

// targetLease reuses a current file lease when the target is the same durable session.
func (n *sessionNavigation) targetLease(path string) (*SessionLease, bool, error) {
	if n.CurrentLease != nil && n.CurrentSessionPath != "" && CanonicalSessionPath(path) == CanonicalSessionPath(n.CurrentSessionPath) {
		return n.CurrentLease, false, nil
	}
	if n.AgentDir == "" {
		return nil, false, nil
	}
	acquire := AcquireSessionLease
	if n.CurrentLease != nil {
		acquire = AcquireRuntimeSessionLease
	}
	lease, err := acquire(path, n.AgentDir)
	return lease, lease != nil, err
}

// prepareNewSession keeps the current persistence mode for the new transcript.
func (n *sessionNavigation) prepareNewSession(parentSession *string) (*preparedReplacement, error) {
	f := NewSessionFile(n.CurrentCWD, parentSession, uint32(n.RLMDepth))
	if n.SessionDir == "" {
		return &preparedReplacement{File: f}, nil
	}
	if err := os.MkdirAll(n.SessionDir, 0700); err != nil {
		return nil, fmt.Errorf("create session directory: %w", err)
	}
	path := filepath.Join(n.SessionDir, SessionFileName(f.SessionID()))
	f.Path = path
	lease, acquired, err := n.targetLease(path)
	if err != nil {
		return nil, fmt.Errorf("acquire session lease: %w", err)
	}
	if err := f.Rewrite(); err != nil {
		if acquired {
			lease.Release()
		}
		return nil, err
	}
	return &preparedReplacement{File: f, Lease: lease}, nil
}

// prepareSwitchSession opens an existing file and validates the effective cwd.
func (n *sessionNavigation) prepareSwitchSession(path string, cwdOverride *string) (*preparedReplacement, error) {
	return n.openReplacement(path, cwdOverride)
}

// prepareImportJSONL copies the requested transcript into SessionDir before opening it.
func (n *sessionNavigation) prepareImportJSONL(input string, cwdOverride *string) (*preparedReplacement, error) {
	info, err := os.Stat(input)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("File not found: %s", input)
	}
	if n.SessionDir == "" {
		return nil, fmt.Errorf("session is still initializing")
	}
	if err = os.MkdirAll(n.SessionDir, 0700); err != nil {
		return nil, fmt.Errorf("create sessions directory: %w", err)
	}
	target := filepath.Join(n.SessionDir, filepath.Base(input))
	lease, acquired, err := n.targetLease(target)
	if err != nil {
		return nil, fmt.Errorf("acquire session lease: %w", err)
	}
	keepLease := false
	defer func() {
		if acquired && !keepLease {
			lease.Release()
		}
	}()
	a, _ := filepath.Abs(input)
	b, _ := filepath.Abs(target)
	sameFile := false
	if targetInfo, err := os.Stat(target); err == nil {
		if !targetInfo.Mode().IsRegular() {
			return nil, fmt.Errorf("Saved session path is not a regular file: %s", target)
		}
		sameFile = os.SameFile(info, targetInfo)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if a != b && !sameFile {
		in, e := os.Open(input)
		if e != nil {
			return nil, e
		}
		out, e := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
		if e != nil {
			in.Close()
			return nil, e
		}
		_, copyErr := io.Copy(out, in)
		closeInErr := in.Close()
		if copyErr == nil {
			copyErr = closeInErr
		}
		if copyErr == nil {
			copyErr = out.Sync()
		}
		closeOutErr := out.Close()
		if copyErr == nil {
			copyErr = closeOutErr
		}
		if copyErr != nil {
			return nil, fmt.Errorf("copy imported session: %w", copyErr)
		}
	}
	result, err := n.openReplacementWithLease(target, cwdOverride, lease)
	keepLease = err == nil
	return result, err
}

func (n *sessionNavigation) openReplacement(path string, cwdOverride *string) (*preparedReplacement, error) {
	lease, acquired, err := n.targetLease(path)
	if err != nil {
		return nil, fmt.Errorf("acquire session lease: %w", err)
	}
	result, err := n.openReplacementWithLease(path, cwdOverride, lease)
	if err != nil && acquired {
		lease.Release()
	}
	return result, err
}

type missingSessionCWDError struct{ file, cwd, fallback string }

func (e missingSessionCWDError) Error() string {
	return fmt.Sprintf("Stored session working directory does not exist: %s\nSession file: %s\nCurrent working directory: %s", e.cwd, e.file, e.fallback)
}

func (n *sessionNavigation) openReplacementWithLease(path string, cwdOverride *string, lease *SessionLease) (*preparedReplacement, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("Saved session path is not a regular file: %s", path)
	}
	if lease != nil {
		core.RepairSessionJSONLDamage(path)
	}
	f, err := OpenSessionFile(path)
	if err != nil {
		return nil, err
	}
	var cwd *string
	if cwdOverride != nil {
		cwd = cwdOverride
	} else {
		storedCWD := f.Header.CWD
		for _, entry := range f.Entries {
			if entry.Type == "cwd_change" {
				if value, ok := rawJSONString(entry.Fields["cwd"]); ok {
					storedCWD = value
				}
			}
		}
		if storedCWD != "" {
			cwd = &storedCWD
		}
	}
	if cwd != nil {
		st, e := os.Stat(*cwd)
		if e != nil || !st.IsDir() {
			return nil, missingSessionCWDError{file: path, cwd: *cwd, fallback: n.CurrentCWD}
		}
	}
	return &preparedReplacement{File: f, CWD: cwd, Lease: lease}, nil
}

// sessionReplacementHooks supplies the worker-owned operations around replacing its live session.
// Implementations should make Install atomic and leave the old session untouched until called.
type sessionReplacementHooks interface {
	RetireSession() error
	RebindCWD(string)
	PrimeSessionUsage(*SessionFile)
	RestoreCompactionClock(*SessionFile)
	InstallSession(*SessionFile, *SessionLease) error
	SetSessionFile(string)
	RestoreSessionModel(string) error
	RebuildSessionContext([]SessionEntry) error
	RefreshSessionState() error
	ReseedServiceTierForReplacement()
	BindScheduledJobs() error
	PrewarmReplacementSession()
	PushRosterDelta()
	SessionStarted()
	ReplacementFailed()
}

// runReplacement serializes teardown, swap and context rebuild after preparation succeeds.
// A preparation failure must be returned before this method is called.
func (n *sessionNavigation) runReplacement(target *preparedReplacement, hooks sessionReplacementHooks) error {
	if target == nil || target.File == nil {
		return fmt.Errorf("prepared replacement is missing its session file")
	}
	n.replacement.Lock()
	defer n.replacement.Unlock()
	if err := hooks.RetireSession(); err != nil {
		return fmt.Errorf("retire session: %w", err)
	}
	if target.CWD != nil {
		hooks.RebindCWD(*target.CWD)
	}
	hooks.PrimeSessionUsage(target.File)
	hooks.RestoreCompactionClock(target.File)
	if err := hooks.InstallSession(target.File, target.Lease); err != nil {
		hooks.ReplacementFailed()
		return fmt.Errorf("install replacement session: %w", err)
	}
	hooks.SetSessionFile(target.File.Path)
	if err := hooks.RestoreSessionModel(target.File.Path); err != nil {
		hooks.ReplacementFailed()
		return fmt.Errorf("restore replacement model: %w", err)
	}
	if err := hooks.RebuildSessionContext(runtimeEntries(target.File.Branch())); err != nil {
		hooks.ReplacementFailed()
		return fmt.Errorf("rebuild replacement context: %w", err)
	}
	if err := hooks.RefreshSessionState(); err != nil {
		hooks.ReplacementFailed()
		return fmt.Errorf("refresh replacement state: %w", err)
	}
	hooks.ReseedServiceTierForReplacement()
	if err := hooks.BindScheduledJobs(); err != nil {
		return fmt.Errorf("bind scheduled jobs: %w", err)
	}
	hooks.PrewarmReplacementSession()
	hooks.PushRosterDelta()
	hooks.SessionStarted()
	return nil
}

// persistSessionCWD records a validated directory change before a session is reopened.
func persistSessionCWD(file *SessionFile, requested string, busy, compacting bool) (string, error) {
	if requested == "~" || strings.HasPrefix(requested, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("Not a directory: %s", requested)
		}
		requested = filepath.Join(home, strings.TrimPrefix(requested, "~/"))
	}
	if busy || compacting {
		return "", fmt.Errorf("Cannot change the working directory while a turn or compaction is running")
	}
	path, err := filepath.Abs(requested)
	if err != nil {
		return "", fmt.Errorf("Not a directory: %s", requested)
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("Not a directory: %s", requested)
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("Not a directory: %s", requested)
	}
	cwdValue, err := json.Marshal(path)
	if err != nil {
		return "", err
	}
	if _, err = file.PersistEntry("cwd_change", map[string]json.RawMessage{"cwd": json.RawMessage(cwdValue)}, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return "", fmt.Errorf("persist cwd change: %w", err)
	}
	return path, nil
}

// prepareNewSessionPayload adapts the worker's JSON payload to the fresh-session preparation.
func (n *sessionNavigation) prepareNewSessionPayload(payload map[string]any) (*preparedReplacement, error) {
	var parent *string
	if value, ok := payload["parentSession"].(string); ok {
		parent = &value
	}
	return n.prepareNewSession(parent)
}

// prepareSwitchSessionPayload adapts the daemon wire's path and optional cwd override.
func (n *sessionNavigation) prepareSwitchSessionPayload(payload map[string]any) (*preparedReplacement, error) {
	path, _ := payload["sessionPath"].(string)
	cwd, _ := payload["cwdOverride"].(string)
	var override *string
	if cwd != "" {
		override = &cwd
	}
	return n.prepareSwitchSession(path, override)
}

// prepareImportJSONLPayload adapts the daemon wire's import path and optional cwd override.
func (n *sessionNavigation) prepareImportJSONLPayload(payload map[string]any) (*preparedReplacement, error) {
	path, _ := payload["inputPath"].(string)
	cwd, _ := payload["cwdOverride"].(string)
	var override *string
	if cwd != "" {
		override = &cwd
	}
	return n.prepareImportJSONL(path, override)
}

// prepareCWDChange persists the change before returning a replacement target; callers can then
// route through the same teardown/swap flow used by switch_session.
func (n *sessionNavigation) prepareCWDChange(file *SessionFile, requested string, busy, compacting bool) (*preparedReplacement, string, error) {
	cwd, err := persistSessionCWD(file, requested, busy, compacting)
	if err != nil {
		return nil, "", err
	}
	path := file.Path
	target, err := n.prepareSwitchSession(path, &cwd)
	if err != nil {
		return nil, "", err
	}
	return target, cwd, nil
}

// sessionNavigationWorker is the worker boundary needed by navigation requests.
type sessionNavigationWorker interface {
	requireCreated(string) error
	runSessionReplacement(string, *preparedReplacement) error
	sessionForCWDChange() (*SessionFile, bool, bool, error)
}

// handleNewSession prepares before the worker tears down its live runtime.
func (n *sessionNavigation) handleNewSession(worker sessionNavigationWorker, payload map[string]any) error {
	if err := worker.requireCreated("new_session"); err != nil {
		return err
	}
	target, err := n.prepareNewSessionPayload(payload)
	if err != nil {
		return err
	}
	return worker.runSessionReplacement("new_session", target)
}

// handleSwitchSession prepares the target before teardown, preserving the old runtime on errors.
func (n *sessionNavigation) handleSwitchSession(worker sessionNavigationWorker, payload map[string]any) error {
	if err := worker.requireCreated("switch_session"); err != nil {
		return err
	}
	target, err := n.prepareSwitchSessionPayload(payload)
	if err != nil {
		return err
	}
	return worker.runSessionReplacement("switch_session", target)
}

// handleImportJSONL imports and validates a copy before replacing the live session.
func (n *sessionNavigation) handleImportJSONL(worker sessionNavigationWorker, payload map[string]any) error {
	if err := worker.requireCreated("import_jsonl"); err != nil {
		return err
	}
	target, err := n.prepareImportJSONLPayload(payload)
	if err != nil {
		return err
	}
	return worker.runSessionReplacement("import_jsonl", target)
}

// handleSetSessionCWD records cwd_change and reopens the same session through replacement.
func (n *sessionNavigation) handleSetSessionCWD(worker sessionNavigationWorker, requested string) error {
	const command = "set_session_cwd"
	if err := worker.requireCreated(command); err != nil {
		return err
	}
	file, busy, compacting, err := worker.sessionForCWDChange()
	if err != nil {
		return err
	}
	target, _, err := n.prepareCWDChange(file, requested, busy, compacting)
	if err != nil {
		return err
	}
	return worker.runSessionReplacement(command, target)
}
