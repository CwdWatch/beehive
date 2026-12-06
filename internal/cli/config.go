package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/daemon"
)

const AppName = "beehive"
const ConfigDirName = ".beehive"
const EnvAgentDir = "BEEHIVE_CODING_AGENT_DIR"
const EnvSessionDir = "BEEHIVE_SESSION_DIR"
const EnvDaemonSocket = "BEEHIVE_DAEMON_SOCKET"
const EnvLegacySessionDir = "BEEHIVE_CODING_AGENT_SESSION_DIR"
const EnvOffline = "BEEHIVE_OFFLINE"
const EnvStartupBenchmark = "BEEHIVE_STARTUP_BENCHMARK"

// Version is overridden by the linker for release builds.
var Version = "0.10.5"

func ExpandTildePath(s string) string {
	if s == "~" {
		if h, e := os.UserHomeDir(); e == nil {
			return h
		}
	}
	if strings.HasPrefix(s, "~/") {
		if h, e := os.UserHomeDir(); e == nil {
			return filepath.Join(h, s[2:])
		}
	}
	return s
}
func GetAgentDir() string {
	if s := os.Getenv(EnvAgentDir); s != "" && utf8.ValidString(s) {
		return ExpandTildePath(s)
	}
	h, e := os.UserHomeDir()
	if e != nil {
		return ""
	}
	return filepath.Join(h, ConfigDirName)
}
func RequireAgentDir() error {
	if s := os.Getenv(EnvAgentDir); s != "" && utf8.ValidString(s) {
		return nil
	}
	if _, e := os.UserHomeDir(); e != nil {
		return fmt.Errorf("HOME or %s is required for agent settings", EnvAgentDir)
	}
	return nil
}
func GetSessionDirEnvOverride() string {
	s, set := os.LookupEnv(EnvSessionDir)
	if !set || !utf8.ValidString(s) {
		s = os.Getenv(EnvLegacySessionDir)
	}
	if s != "" && utf8.ValidString(s) {
		return ExpandTildePath(s)
	}
	return ""
}
func IsTruthyEnvFlag(s string) bool {
	s = strings.ToLower(s)
	return s == "1" || s == "true" || s == "yes"
}
func ResolveDaemonSocketPath(flag *string) string {
	if flag != nil {
		return ExpandTildePath(*flag)
	}
	if value := os.Getenv(EnvDaemonSocket); value != "" {
		return ExpandTildePath(value)
	}
	return daemon.DefaultDaemonSocketPath()
}

func PackagedVersion() string {
	dir := os.Getenv("BEEHIVE_PACKAGE_DIR")
	if dir == "" || !utf8.ValidString(dir) {
		executable, err := os.Executable()
		if err == nil {
			dir = filepath.Dir(executable)
		} else {
			dir = "."
		}
	}
	dir = ExpandTildePath(dir)
	b, e := os.ReadFile(filepath.Join(dir, "package.json"))
	if e != nil {
		return Version
	}
	var manifest map[string]json.RawMessage
	var version string
	if !utf8.Valid(b) || json.Unmarshal(b, &manifest) != nil || json.Unmarshal(manifest["version"], &version) != nil || strings.TrimSpace(version) == "" {
		return Version
	}
	return strings.TrimSpace(version)
}
