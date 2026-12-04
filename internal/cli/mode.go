package cli

import "path/filepath"
import "strings"

type AppMode string

const (
	AppModeInteractive AppMode = "interactive"
	AppModePrint       AppMode = "print"
	AppModeJson        AppMode = "json"
	AppModeRpc         AppMode = "rpc"
	AppModeAcp         AppMode = "acp"
	AppModeDaemon      AppMode = "daemon"
)

func ResolveAppMode(parsed Args, stdinIsTTY bool) AppMode {
	if parsed.Mode != nil {
		switch *parsed.Mode {
		case ModeDaemon:
			return AppModeDaemon
		case ModeRpc:
			return AppModeRpc
		case ModeAcp:
			return AppModeAcp
		case ModeJson:
			return AppModeJson
		}
	}
	if parsed.Print || !stdinIsTTY {
		return AppModePrint
	}
	return AppModeInteractive
}
func (m AppMode) String() string { return string(m) }

type InitialGoal struct {
	Objective   string
	TokenBudget *uint32
}
type RuntimeConfig struct {
	Cwd, AgentDir                         string
	SessionDir                            *string
	Provider, Model, ApiKey, SystemPrompt *string
	AppendSystemPrompt                    []string
	Thinking                              *string
	Models                                *[]string
	Skills                                []string
	NoSkills                              bool
	PromptTemplates                       []string
	NoPromptTemplates, NoContextFiles     bool
	Autonomous                            *AutonomousConfig
	ExecutionMode                         *AppMode
	TelemetryDisabled, SerializedRefine   bool
	InitialGoal                           *InitialGoal
}
type SessionOptions struct {
	ContinueRecent, ResumeBare bool
	Resume, Fork               *string
	NoSession                  bool
	SessionDir                 *string
	CwdFromFlag                bool
}
type RunOptions struct {
	AppMode                               AppMode
	Config                                RuntimeConfig
	Session                               SessionOptions
	Messages, FileArgs                    []string
	DaemonSocket                          *string
	ListModels                            **string
	InitialMessage                        *string
	InitialImages                         []any
	Verbose, Offline, AgentsViewRequested bool
	AttachAgent                           *string
}
type MissingSubsystem string

const (
	MissingSessionEngine  MissingSubsystem = "the session engine (bh-core)"
	MissingModelRegistry  MissingSubsystem = "the model registry (bh-ai)"
	MissingPackageManager MissingSubsystem = "the capability package manager (bh-core)"
)

func (m MissingSubsystem) SubsystemName() string { return string(m) }
func (m MissingSubsystem) Error() string {
	return "this invocation needs " + string(m) + ", which is not linked into the binary yet"
}

type Runtime interface{ Run(RunOptions) (int, error) }
type UnavailableRuntime struct{}

func (UnavailableRuntime) Run(o RunOptions) (int, error) {
	if o.ListModels != nil {
		return 0, MissingModelRegistry
	}
	return 0, MissingSessionEngine
}
func ResolveCwd(raw *string) string {
	if raw != nil {
		return *raw
	}
	return "."
}
func SessionDirectory(path *string) string {
	if path == nil {
		return ""
	}
	return filepath.Clean(*path)
}

func AutonomousConfigFromArgs(a Args) *AutonomousConfig {
	if !a.Autonomous && a.AutonomousGates == nil && a.AutonomousGateRetries == nil && a.AutonomousGateTimeoutMs == nil && a.AutonomousMaxContinuations == nil && a.AutonomousMaxTurns == nil && a.AutonomousMaxTokens == nil && a.AutonomousTimeoutMs == nil {
		return nil
	}
	out := &AutonomousConfig{MaxContinuations: a.AutonomousMaxContinuations, MaxTurns: a.AutonomousMaxTurns, MaxTokens: a.AutonomousMaxTokens, TimeoutMs: a.AutonomousTimeoutMs}
	if a.AutonomousGates != nil || a.AutonomousGateRetries != nil || a.AutonomousGateTimeoutMs != nil {
		var cmds []string
		if a.AutonomousGates != nil {
			cmds = *a.AutonomousGates
		}
		out.Gates = &AutonomousGates{Commands: cmds, MaxRetries: a.AutonomousGateRetries, TimeoutMs: a.AutonomousGateTimeoutMs}
	}
	return out
}
func RuntimeConfigFromArgs(a Args, cwd, agentDir string, sessionDir *string, mode AppMode, telemetryDisabled bool) RuntimeConfig {
	resolve := func(paths []string) []string {
		out := make([]string, 0, len(paths))
		for _, v := range paths {
			trim := strings.TrimSpace(v)
			local := true
			for _, prefix := range []string{"npm:", "git:", "github:", "http:", "https:", "ssh:"} {
				if strings.HasPrefix(trim, prefix) {
					local = false
					break
				}
			}
			if local && !filepath.IsAbs(v) {
				v = filepath.Join(cwd, v)
			}
			out = append(out, v)
		}
		return out
	}
	var execution *AppMode
	if mode != AppModeDaemon {
		execution = &mode
	}
	serialized := mode != AppModeInteractive && mode != AppModeDaemon
	var initial *InitialGoal
	if a.Goal != nil {
		initial = &InitialGoal{Objective: *a.Goal, TokenBudget: a.GoalTokenBudget}
	}
	return RuntimeConfig{Cwd: cwd, AgentDir: agentDir, SessionDir: sessionDir, Provider: a.Provider, Model: a.Model, ApiKey: a.ApiKey, SystemPrompt: a.SystemPrompt, AppendSystemPrompt: append([]string(nil), a.AppendSystemPrompt...), Thinking: a.Thinking, Models: a.Models, Skills: resolve(a.Skills), NoSkills: a.NoSkills, PromptTemplates: resolve(a.PromptTemplates), NoPromptTemplates: a.NoPromptTemplates, NoContextFiles: a.NoContextFiles, Autonomous: AutonomousConfigFromArgs(a), ExecutionMode: execution, TelemetryDisabled: telemetryDisabled, SerializedRefine: serialized, InitialGoal: initial}
}
