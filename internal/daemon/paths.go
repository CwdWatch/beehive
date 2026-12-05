package daemon

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const AgentDirEnv = "BEEHIVE_CODING_AGENT_DIR"
const SessionDirEnv = "BEEHIVE_SESSION_DIR"
const ConfigDirName = ".beehive"

func HomeDir() (string, error) {
	h := os.Getenv("HOME")
	if h == "" {
		h = os.Getenv("USERPROFILE")
	}
	if h == "" {
		return "", fmt.Errorf("home directory not found: set HOME (or USERPROFILE on Windows)")
	}
	return h, nil
}
func ExpandTilde(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		h, e := HomeDir()
		if e != nil {
			return "", e
		}
		if path == "~" {
			return h, nil
		}
		return filepath.Join(h, path[2:]), nil
	}
	return path, nil
}
func AgentDir() (string, error) {
	if d := os.Getenv(AgentDirEnv); d != "" {
		return ExpandTilde(d)
	}
	h, e := HomeDir()
	if e != nil {
		return "", e
	}
	return filepath.Join(h, ConfigDirName), nil
}
func SessionsDir(agentDir string) (string, error) {
	if d := os.Getenv(SessionDirEnv); d != "" {
		return ExpandTilde(d)
	}
	return filepath.Join(agentDir, "sessions"), nil
}
func LogsDir(agentDir string) string { return filepath.Join(agentDir, "logs") }
func HashKey(input string, chars int) string {
	h := sha256.Sum256([]byte(input))
	s := fmt.Sprintf("%x", h)
	if chars < 0 {
		chars = 0
	}
	if chars > len(s) {
		chars = len(s)
	}
	return s[:chars]
}
func DaemonLogPath(socketPath, agentDir string) string {
	base := filepath.Base(socketPath)
	if base == "." || base == string(filepath.Separator) {
		base = "daemon.sock"
	}
	return filepath.Join(LogsDir(agentDir), fmt.Sprintf("%s.%s.log", base, HashKey(socketPath, 8)))
}
func EnsureDir(path string) error {
	if e := os.MkdirAll(path, 0700); e != nil {
		return e
	}
	_ = os.Chmod(path, 0700)
	return nil
}
func MtimeAge(path string) (time.Duration, bool) {
	st, e := os.Stat(path)
	if e != nil {
		return 0, false
	}
	d := time.Since(st.ModTime())
	if d < 0 {
		return 0, false
	}
	return d, true
}

type RotatingLog struct {
	Path     string
	maxBytes int64
}

func NewRotatingLog(path string) *RotatingLog {
	return &RotatingLog{Path: path, maxBytes: 5 * 1024 * 1024}
}
func (l *RotatingLog) Append(line string) {
	_ = os.MkdirAll(filepath.Dir(l.Path), 0700)
	max := l.maxBytes
	if max == 0 {
		max = 5 * 1024 * 1024
	}
	payload := []byte(line + "\n")
	f, e := os.OpenFile(l.Path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return
	}
	st, e := f.Stat()
	if e == nil && st.Size()+int64(len(payload)) > max {
		_ = f.Close()
		_ = os.Rename(l.Path, strings.TrimSuffix(l.Path, filepath.Ext(l.Path))+".log.1")
		f, e = os.OpenFile(l.Path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if e != nil {
			return
		}
	}
	_, _ = io.WriteString(f, string(payload))
	_ = f.Close()
}
