package daemon

import (
	"fmt"
	"strings"
)

type RLMSpawnRequest struct {
	Task     string
	Name     string
	Model    *string
	CWD      *string
	Thinking *string
}
type RLMCreateSessionRequest struct {
	Name     string
	Model    string
	CWD      string
	Thinking *string
}
type RLMSpawnHandle struct {
	ChildID     string
	SessionName string
	SessionDir  string
}
type RLMCreateSessionHandle struct {
	ActiveSessionID string
	SessionID       string
	SessionFile     string
	Name            string
}
type RLMChildResult struct {
	ChildID string
	Status  string
	Answer  string
	Error   *string
}
type RLMSubagentEntry struct {
	ChildID     string
	SessionName string
	Status      string
	Activity    string
}

// CreateSessionLaunchEnv builds the minimal child env and carries telemetry opt-out vars.
func CreateSessionLaunchEnv(model string, readEnv func(string) (string, bool), providerEnvKey func(string) string) map[string]string {
	env := map[string]string{}
	for _, key := range []string{"PATH", "DO_NOT_TRACK", "BEEHIVE_TELEMETRY_DISABLED", "BEEHIVE_TELEMETRY_OPTOUT"} {
		if value, ok := readEnv(key); ok {
			env[key] = value
		}
	}
	provider := model
	if before, _, ok := strings.Cut(model, "/"); ok {
		provider = before
	}
	if key := providerEnvKey(provider); key != "" {
		if value, ok := readEnv(key); ok {
			env[key] = value
		}
	}
	return env
}

// ResolveThinking selects explicit/configured effort over inherited effort.
func ResolveThinking(configured, requested, inherited *string) (*string, error) {
	selected := configured
	if selected == nil {
		selected = requested
	}
	if configured != nil && requested != nil && *configured != *requested {
		return nil, fmt.Errorf("requested thinking level conflicts with model policy")
	}
	if selected != nil {
		return selected, nil
	}
	return inherited, nil
}
