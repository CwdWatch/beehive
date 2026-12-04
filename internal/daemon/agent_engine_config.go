package daemon

import "path/filepath"

// AgentEngineConfig contains process defaults and worker-owned session paths.
type AgentEngineConfig struct {
	CWD                 string                `json:"cwd"`
	AgentDir            string                `json:"agentDir"`
	Provider            *string               `json:"provider,omitempty"`
	Model               *string               `json:"model,omitempty"`
	APIKey              *string               `json:"apiKey,omitempty"`
	Thinking            *string               `json:"thinking,omitempty"`
	SessionDir          *string               `json:"sessionDir,omitempty"`
	SessionFile         *string               `json:"sessionFile,omitempty"`
	FauxScript          *string               `json:"fauxScript,omitempty"`
	SupervisorLink      *SupervisorLinkConfig `json:"supervisorLink,omitempty"`
	TelemetryDisabled   *bool                 `json:"telemetryDisabled,omitempty"`
	QueuedSteeringProbe func() bool           `json:"-"`
}

// SupervisorLinkConfig identifies and authenticates this worker to its supervisor.
type SupervisorLinkConfig struct {
	SocketPath      string `json:"socketPath"`
	ActiveSessionID string `json:"activeSessionId"`
	WorkerToken     string `json:"workerToken"`
}

// CreateSessionResources captures optional create-command session controls.
type CreateSessionResources struct {
	SystemPrompt       *string  `json:"systemPrompt,omitempty"`
	AppendSystemPrompt []string `json:"appendSystemPrompt,omitempty"`
	Skills             []string `json:"skills,omitempty"`
	PromptTemplates    []string `json:"promptTemplates,omitempty"`
	Autonomous         any      `json:"autonomous,omitempty"`
	ExecutionMode      *string  `json:"executionMode,omitempty"`
}

// RestoredSessionModel records the model restored for one session file.
type RestoredSessionModel struct {
	SessionFile     string  `json:"sessionFile"`
	Provider        *string `json:"provider,omitempty"`
	Model           *string `json:"model,omitempty"`
	FallbackMessage *string `json:"fallbackMessage,omitempty"`
}

// StartupScope is a create-time allowlist used to select the initial model.
type StartupScope struct {
	ScopedModels []string `json:"scopedModels,omitempty"`
	Patterns     []string `json:"patterns,omitempty"`
	IsContinuing bool     `json:"isContinuing,omitempty"`
}

// SessionPath resolves the configured conversation file, if any.
func (c AgentEngineConfig) SessionPath() (string, bool) {
	if c.SessionFile != nil {
		return filepath.Clean(*c.SessionFile), true
	}
	return "", false
}
