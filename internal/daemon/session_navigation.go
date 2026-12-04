package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// PreparedReplacement is a validated session file and its selected working directory.
type PreparedReplacement struct {
	File *SessionFile
	CWD  *string
}

// SessionNavigation prepares session replacements before callers retire their current runtime.
type SessionNavigation struct {
	SessionDir, CurrentCWD string
	RLMDepth               uint64
}

// PrepareNewSession creates a fresh durable transcript in the configured session directory.
func (n SessionNavigation) PrepareNewSession(parentSession *string) (*PreparedReplacement, error) {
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
	return &PreparedReplacement{File: f}, nil
}

// PrepareSwitchSession opens an existing file and validates the effective cwd.
func (n SessionNavigation) PrepareSwitchSession(path string, cwdOverride *string) (*PreparedReplacement, error) {
	return n.openReplacement(path, cwdOverride)
}

// PrepareImportJSONL copies the requested transcript into SessionDir before opening it.
func (n SessionNavigation) PrepareImportJSONL(input string, cwdOverride *string) (*PreparedReplacement, error) {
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

func (n SessionNavigation) openReplacement(path string, cwdOverride *string) (*PreparedReplacement, error) {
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
	return &PreparedReplacement{File: f, CWD: cwd}, nil
}
