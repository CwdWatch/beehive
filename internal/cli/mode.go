package cli

import "path/filepath"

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
