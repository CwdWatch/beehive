package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// preparedReplacement is a validated session file and its selected working directory.
type preparedReplacement struct {
	File *SessionFile
	CWD  *string
}

// sessionNavigation prepares session replacements before callers retire their current runtime.
type sessionNavigation struct {
	SessionDir, CurrentCWD string
	RLMDepth               uint64
	replacement            sync.Mutex
}

// prepareNewSession creates a fresh durable transcript in the configured session directory.
func (n *sessionNavigation) prepareNewSession(parentSession *string) (*preparedReplacement, error) {
	if n.SessionDir == "" {
		return nil, fmt.Errorf("session directory is empty")
	}
	if err := os.MkdirAll(n.SessionDir, 0700); err != nil {
		return nil, fmt.Errorf("create session directory: %w", err)
	}
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		return nil, fmt.Errorf("create session id: %w", err)
	}
	idBytes[6] = (idBytes[6] & 0x0f) | 0x40
	idBytes[8] = (idBytes[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(idBytes)
	id := encoded[:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:]
	version := uint32(3)
	h := SessionHeader{Version: &version, ID: id, Timestamp: time.Now().UTC().Format(time.RFC3339Nano), CWD: n.CurrentCWD, ParentSession: parentSession, RLMDepth: &n.RLMDepth}
	header, err := SessionHeaderLine(h)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(n.SessionDir, SessionFileName(id))
	if err := os.WriteFile(path, append(header, '\n'), 0600); err != nil {
		return nil, fmt.Errorf("create session file: %w", err)
	}
	f, err := OpenSessionFile(path)
	if err != nil {
		return nil, err
	}
	return &preparedReplacement{File: f}, nil
}

// prepareSwitchSession opens an existing file and validates the effective cwd.
func (n *sessionNavigation) prepareSwitchSession(path string, cwdOverride *string) (*preparedReplacement, error) {
	return n.openReplacement(path, cwdOverride)
}

// prepareImportJSONL copies the requested transcript into SessionDir before opening it.
func (n *sessionNavigation) prepareImportJSONL(input string, cwdOverride *string) (*preparedReplacement, error) {
	info, err := os.Stat(input)
	if err != nil || info.IsDir() {
		return nil, fmt.Errorf("File not found: %s", input)
	}
	if n.SessionDir == "" {
		return nil, fmt.Errorf("session is still initializing")
	}
	if err = os.MkdirAll(n.SessionDir, 0700); err != nil {
		return nil, fmt.Errorf("create sessions directory: %w", err)
	}
	target := filepath.Join(n.SessionDir, filepath.Base(input))
	a, _ := filepath.Abs(input)
	b, _ := filepath.Abs(target)
	if a != b {
		src, e := os.ReadFile(input)
		if e != nil {
			return nil, e
		}
		if e = os.WriteFile(target, src, 0600); e != nil {
			return nil, e
		}
	}
	return n.openReplacement(target, cwdOverride)
}

func (n *sessionNavigation) openReplacement(path string, cwdOverride *string) (*preparedReplacement, error) {
	f, err := OpenSessionFile(path)
	if err != nil {
		return nil, err
	}
	var cwd *string
	if cwdOverride != nil {
		cwd = cwdOverride
	} else if f.Header.CWD != "" {
		v := f.Header.CWD
		cwd = &v
	}
	if cwd != nil {
		st, e := os.Stat(*cwd)
		if e != nil || !st.IsDir() {
			return nil, fmt.Errorf("Stored session working directory does not exist: %s\nSession file: %s\nCurrent working directory: %s", *cwd, path, n.CurrentCWD)
		}
	}
	return &preparedReplacement{File: f, CWD: cwd}, nil
}

// sessionReplacementHooks supplies the worker-owned operations around replacing its live session.
// Implementations should make Install atomic and leave the old session untouched until called.
type sessionReplacementHooks interface {
	RetireSession() error
	RebindCWD(string)
	InstallSession(*SessionFile) error
	RestoreSessionModel(string) error
	RebuildSessionContext(*SessionFile) error
	RefreshSessionState() error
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
	if err := hooks.InstallSession(target.File); err != nil {
		return fmt.Errorf("install replacement session: %w", err)
	}
	if err := hooks.RestoreSessionModel(target.File.Path); err != nil {
		return fmt.Errorf("restore replacement model: %w", err)
	}
	if err := hooks.RebuildSessionContext(target.File); err != nil {
		return fmt.Errorf("rebuild replacement context: %w", err)
	}
	if err := hooks.RefreshSessionState(); err != nil {
		return fmt.Errorf("refresh replacement state: %w", err)
	}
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
