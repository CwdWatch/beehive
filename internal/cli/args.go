package cli

import (
	"fmt"
	"strconv"
	"strings"
)

const InternalRuntimeCommandMarker = "\x00beehive-runtime-command"

var ThinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

type Mode string

const (
	ModeText   Mode = "text"
	ModeJson   Mode = "json"
	ModeRpc    Mode = "rpc"
	ModeAcp    Mode = "acp"
	ModeDaemon Mode = "daemon"
)

func ParseMode(s string) (Mode, bool) {
	m := Mode(s)
	switch m {
	case ModeText, ModeJson, ModeRpc, ModeAcp, ModeDaemon:
		return m, true
	}
	return "", false
}

type Diagnostic struct {
	IsError bool
	Message string
}
type AutonomousGates struct {
	Commands   []string
	MaxRetries *uint32
	TimeoutMs  *uint64
}
type AutonomousConfig struct {
	MaxContinuations *uint32
	MaxTurns         *uint32
	MaxTokens        *uint64
	TimeoutMs        *uint64
	Gates            *AutonomousGates
}
type Args struct {
	Provider, Model, ApiKey, Cwd, SystemPrompt     *string
	AppendSystemPrompt                             []string
	Thinking                                       *string
	Continue                                       bool
	ResumeBare                                     bool
	Resume                                         *string
	Help, Version                                  bool
	Mode                                           *Mode
	DaemonSocket                                   *string
	NoSession                                      bool
	Fork, SessionDir                               *string
	Models                                         *[]string
	Print                                          bool
	Export                                         *string
	NoSkills                                       bool
	Skills, PromptTemplates                        []string
	NoPromptTemplates, NoContextFiles              bool
	Autonomous                                     bool
	AutonomousGates                                *[]string
	AutonomousGateRetries                          *uint32
	AutonomousGateTimeoutMs                        *uint64
	AutonomousMaxContinuations, AutonomousMaxTurns *uint32
	AutonomousMaxTokens, AutonomousTimeoutMs       *uint64
	Goal                                           *string
	GoalTokenBudget                                *uint32
	ListModels                                     **string
	Offline, Verbose                               bool
	Messages, FileArgs                             []string
	Diagnostics                                    []Diagnostic
}

func (a Args) HasResume() bool { return a.ResumeBare || a.Resume != nil }
func ParseThinkingLevel(s string) (string, bool) {
	for _, v := range ThinkingLevels {
		if s == v {
			return v, true
		}
	}
	return "", false
}
func parsePositive(s, flag string, bits int, ds *[]Diagnostic) uint64 {
	n, e := strconv.ParseUint(strings.TrimPrefix(strings.TrimSpace(s), "+"), 10, bits)
	if e != nil || n == 0 {
		max := "u32::MAX (4294967295)"
		if bits == 64 {
			max = "u64::MAX (18446744073709551615)"
		}
		*ds = append(*ds, Diagnostic{true, fmt.Sprintf("%s must be a positive integer between 1 and %s", flag, max)})
		return 0
	}
	return n
}
func ParseArgs(argv []string) Args {
	a := Args{}
	internal := len(argv) > 0 && argv[0] == InternalRuntimeCommandMarker
	i := 0
	if internal {
		i++
	}
	end := false
	setstr := func(p **string, v string) { *p = &v }
	take := func(flag string) (string, bool) {
		if i+1 >= len(argv) {
			a.Diagnostics = append(a.Diagnostics, Diagnostic{true, flag + " requires a value"})
			return "", false
		}
		v := argv[i+1]
		free := flag == "--goal" || flag == "--autonomous-gate"
		prompt := flag == "--system-prompt" || flag == "--append-system-prompt"
		if v == "--" || (!prompt && strings.HasPrefix(v, "-") && (!free || strings.HasPrefix(v, "--"))) {
			a.Diagnostics = append(a.Diagnostics, Diagnostic{true, flag + " requires a value"})
			return "", false
		}
		i++
		return v, true
	}
	for i < len(argv) {
		x := argv[i]
		if end {
			a.Messages = append(a.Messages, x)
			i++
			continue
		}
		if x == "--" {
			end = true
			i++
			continue
		}
		switch x {
		case "--help", "-h":
			a.Help = true
		case "--version", "-v":
			a.Version = true
		case "--continue", "-c":
			a.Continue = true
		case "--resume", "-r":
			if i+1 < len(argv) && argv[i+1] != "" && !strings.HasPrefix(argv[i+1], "-") && !strings.HasPrefix(argv[i+1], "@") {
				i++
				setstr(&a.Resume, argv[i])
			} else if i+1 < len(argv) && argv[i+1] == "" {
				a.ResumeBare = true
				i++
			} else {
				a.ResumeBare = true
			}
		case "--no-session":
			a.NoSession = true
		case "--print", "-p":
			a.Print = true
			if i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "@") && (!strings.HasPrefix(argv[i+1], "-") || strings.HasPrefix(argv[i+1], "---")) {
				i++
				a.Messages = append(a.Messages, argv[i])
			}
		case "--offline":
			a.Offline = true
		case "--verbose":
			a.Verbose = true
		case "--no-skills", "-ns":
			a.NoSkills = true
		case "--no-prompt-templates", "-np":
			a.NoPromptTemplates = true
		case "--no-context-files", "-nc":
			a.NoContextFiles = true
		case "--autonomous":
			a.Autonomous = true
		case "--mode", "--daemon-socket", "--provider", "--model", "--api-key", "--cwd", "--system-prompt", "--append-system-prompt", "--fork", "--session-dir", "--models", "--thinking", "--skill", "--prompt-template", "--goal", "--goal-token-budget", "--autonomous-gate", "--autonomous-gate-retries", "--autonomous-gate-timeout-ms", "--autonomous-max-continuations", "--autonomous-max-turns", "--autonomous-max-tokens", "--autonomous-timeout-ms":
			if strings.HasPrefix(x, "--autonomous-") {
				a.Autonomous = true
			}
			v, ok := take(x)
			if !ok {
				break
			}
			switch x {
			case "--mode":
				m, ok := ParseMode(v)
				if ok {
					a.Mode = &m
				} else {
					a.Diagnostics = append(a.Diagnostics, Diagnostic{true, fmt.Sprintf("Invalid --mode %q. Valid values: text, json, rpc, acp, daemon", v)})
				}
			case "--daemon-socket":
				setstr(&a.DaemonSocket, v)
			case "--provider":
				setstr(&a.Provider, v)
			case "--model":
				setstr(&a.Model, v)
			case "--api-key":
				setstr(&a.ApiKey, v)
			case "--cwd":
				setstr(&a.Cwd, v)
			case "--system-prompt":
				setstr(&a.SystemPrompt, v)
			case "--append-system-prompt":
				a.AppendSystemPrompt = append(a.AppendSystemPrompt, v)
			case "--fork":
				setstr(&a.Fork, v)
			case "--session-dir":
				setstr(&a.SessionDir, v)
			case "--models":
				z := strings.Split(v, ",")
				for j := range z {
					z[j] = strings.TrimSpace(z[j])
				}
				a.Models = &z
			case "--thinking":
				if z, ok := ParseThinkingLevel(v); ok {
					a.Thinking = &z
				} else {
					a.Diagnostics = append(a.Diagnostics, Diagnostic{true, "Invalid thinking level " + strconv.Quote(v) + ". Valid values: " + strings.Join(ThinkingLevels, ", ")})
				}
			case "--skill":
				a.Skills = append(a.Skills, v)
			case "--prompt-template":
				a.PromptTemplates = append(a.PromptTemplates, v)
			case "--goal":
				if strings.TrimSpace(v) == "" {
					a.Diagnostics = append(a.Diagnostics, Diagnostic{true, "--goal requires a non-empty objective"})
				} else {
					setstr(&a.Goal, v)
				}
			case "--goal-token-budget":
				a.GoalTokenBudget = nil
				n := parsePositive(v, x, 32, &a.Diagnostics)
				if n > 0 {
					z := uint32(n)
					a.GoalTokenBudget = &z
				}
			default:
				a.Autonomous = true
				switch x {
				case "--autonomous-gate":
					if a.AutonomousGates == nil {
						z := []string{}
						a.AutonomousGates = &z
					}
					*a.AutonomousGates = append(*a.AutonomousGates, v)
				case "--autonomous-gate-retries":
					a.AutonomousGateRetries = nil
					n := parsePositive(v, x, 32, &a.Diagnostics)
					if n > 0 {
						z := uint32(n)
						a.AutonomousGateRetries = &z
					}
				case "--autonomous-gate-timeout-ms":
					a.AutonomousGateTimeoutMs = nil
					n := parsePositive(v, x, 64, &a.Diagnostics)
					if n > 0 {
						a.AutonomousGateTimeoutMs = &n
					}
				case "--autonomous-max-continuations":
					a.AutonomousMaxContinuations = nil
					n := parsePositive(v, x, 32, &a.Diagnostics)
					if n > 0 {
						z := uint32(n)
						a.AutonomousMaxContinuations = &z
					}
				case "--autonomous-max-turns":
					a.AutonomousMaxTurns = nil
					n := parsePositive(v, x, 32, &a.Diagnostics)
					if n > 0 {
						z := uint32(n)
						a.AutonomousMaxTurns = &z
					}
				case "--autonomous-max-tokens":
					a.AutonomousMaxTokens = nil
					n := parsePositive(v, x, 64, &a.Diagnostics)
					if n > 0 {
						a.AutonomousMaxTokens = &n
					}
				case "--autonomous-timeout-ms":
					a.AutonomousTimeoutMs = nil
					n := parsePositive(v, x, 64, &a.Diagnostics)
					if n > 0 {
						a.AutonomousTimeoutMs = &n
					}
				}
			}
		case "--export":
			if internal {
				if i+1 < len(argv) {
					i++
					setstr(&a.Export, argv[i])
				} else {
					a.Diagnostics = append(a.Diagnostics, Diagnostic{true, "--export requires a value"})
				}
			} else {
				a.Diagnostics = append(a.Diagnostics, Diagnostic{true, "--export was removed. Use \"beehive session export <file> [output]\"."})
				if i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") {
					i++
				}
			}
		case "--list-models":
			if internal {
				var v *string
				if i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") && !strings.HasPrefix(argv[i+1], "@") {
					i++
					z := argv[i]
					v = &z
				}
				a.ListModels = &v
			} else {
				a.Diagnostics = append(a.Diagnostics, Diagnostic{true, "--list-models was removed. Use \"beehive model list [search]\"."})
				if i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") && !strings.HasPrefix(argv[i+1], "@") {
					i++
				}
			}
		default:
			if strings.HasPrefix(x, "--resume=") {
				z := strings.TrimPrefix(x, "--resume=")
				if z == "" {
					a.ResumeBare = true
				} else {
					setstr(&a.Resume, z)
				}
			} else if strings.HasPrefix(x, "--export=") {
				a.Diagnostics = append(a.Diagnostics, Diagnostic{true, "--export was removed. Use \"beehive session export <file> [output]\"."})
			} else if strings.HasPrefix(x, "--list-models=") {
				a.Diagnostics = append(a.Diagnostics, Diagnostic{true, "--list-models was removed. Use \"beehive model list [search]\"."})
			} else if strings.HasPrefix(x, "@") {
				a.FileArgs = append(a.FileArgs, x[1:])
			} else if strings.HasPrefix(x, "-") {
				a.Diagnostics = append(a.Diagnostics, Diagnostic{true, "Unknown option: " + x})
			} else {
				a.Messages = append(a.Messages, x)
			}
		}
		i++
	}
	if a.GoalTokenBudget != nil && a.Goal == nil {
		a.Diagnostics = append(a.Diagnostics, Diagnostic{true, "--goal-token-budget requires --goal"})
	}

	return a
}
