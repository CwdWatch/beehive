package types

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	EnvAgentDir   = "BEEHIVE_CODING_AGENT_DIR"
	ConfigDirName = ".beehive"
)

func HomeDir() (string, bool) { h, ok := os.LookupEnv("HOME"); return h, ok && h != "" }
func AgentDir() (string, bool) {
	if d := os.Getenv(EnvAgentDir); d != "" {
		if d == "~" || strings.HasPrefix(d, "~/") {
			if h, ok := HomeDir(); ok {
				if d == "~" {
					return h, true
				}
				return filepath.Join(h, d[2:]), true
			}
		}
		return d, true
	}
	h, ok := HomeDir()
	if !ok {
		return "", false
	}
	return filepath.Join(h, ConfigDirName), true
}
