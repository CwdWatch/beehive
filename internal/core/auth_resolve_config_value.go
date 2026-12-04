package core

import (
	"os"
	"os/exec"
	"strings"
	"sync"
)

var configCommandCache = struct {
	sync.Mutex
	values map[string]string
}{values: map[string]string{}}

// ResolveConfigValue resolves a command, environment variable, or literal.
func ResolveConfigValue(config string) *string {
	if strings.HasPrefix(config, "!") {
		return executeConfigCommand(config, config[1:])
	}
	return resolveEnvOrLiteral(config)
}

// ResolveConfigValueUncached bypasses command-result caching.
func ResolveConfigValueUncached(config string) *string {
	if strings.HasPrefix(config, "!") {
		return runConfigCommand(config[1:])
	}
	return resolveEnvOrLiteral(config)
}
func resolveEnvOrLiteral(config string) *string {
	if value, ok := os.LookupEnv(config); ok {
		if value == "" {
			return nil
		}
		return &value
	}
	return &config
}
func executeConfigCommand(key, command string) *string {
	configCommandCache.Lock()
	defer configCommandCache.Unlock()
	if v, ok := configCommandCache.values[key]; ok {
		return &v
	}
	value := runConfigCommand(command)
	if value != nil {
		configCommandCache.values[key] = *value
	}
	return value
}
func runConfigCommand(command string) *string {
	cmd := exec.Command("bash", "-c", command)
	cmd.Stdin = nil
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	value := strings.TrimSpace(string(out))
	if value == "" {
		return nil
	}
	return &value
}
