package core

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const AutonomousBudgetUsage = "Usage: /autonomous [status|off] or /autonomous on [--max-continuations <n|unlimited>] [--max-turns <n|unlimited>] [--max-tokens <n|unlimited>] [--timeout-ms <n|unlimited>] [--gate <command>] [--gate-retries <n>] [--gate-timeout-ms <n>] [--subagent-keep-alive-ms <n>]"

type GoalCommandKind string

const (
	GoalStatusCommand GoalCommandKind = "status"
	GoalClearCommand  GoalCommandKind = "clear"
	GoalPauseCommand  GoalCommandKind = "pause"
	GoalResumeCommand GoalCommandKind = "resume"
	GoalStartCommand  GoalCommandKind = "start"
)

type GoalCommand struct {
	Kind        GoalCommandKind
	Objective   string
	TokenBudget *uint64
}

func ParseGoalCommand(args string) (GoalCommand, error) {
	s := strings.TrimSpace(args)
	switch strings.ToLower(s) {
	case "", "status":
		return GoalCommand{Kind: GoalStatusCommand}, nil
	case "clear", "stop":
		return GoalCommand{Kind: GoalClearCommand}, nil
	case "pause":
		return GoalCommand{Kind: GoalPauseCommand}, nil
	case "resume":
		return GoalCommand{Kind: GoalResumeCommand}, nil
	}
	parts := strings.Fields(s)
	var budget *uint64
	obj := s
	if len(parts) > 0 && (parts[0] == "--budget" || parts[0] == "--token-budget" || strings.HasPrefix(parts[0], "--budget=") || strings.HasPrefix(parts[0], "--token-budget=")) {
		var value string
		if i := strings.IndexByte(parts[0], '='); i >= 0 {
			value = parts[0][i+1:]
			obj = strings.TrimSpace(strings.TrimPrefix(s, parts[0]))
		} else if len(parts) > 1 {
			value = parts[1]
			obj = strings.TrimSpace(strings.TrimPrefix(s, parts[0]+" "+parts[1]))
		} else {
			return GoalCommand{}, fmt.Errorf("Usage: /goal [--budget <tokens>] <objective>")
		}
		n, e := strconv.ParseUint(value, 10, 64)
		if e != nil || n == 0 {
			return GoalCommand{}, fmt.Errorf("Goal token budget must be a positive integer.")
		}
		budget = &n
	}
	obj = strings.TrimSpace(obj)
	if obj == "" {
		return GoalCommand{}, fmt.Errorf("Goal objective must not be empty.")
	}
	if utf8.RuneCountInString(obj) > MaxThreadGoalObjectiveChars {
		return GoalCommand{}, fmt.Errorf("Goal objective must be at most %d characters.", MaxThreadGoalObjectiveChars)
	}
	return GoalCommand{Kind: GoalStartCommand, Objective: obj, TokenBudget: budget}, nil
}

type AutonomousCommandKind string

const (
	AutonomousStatusCommand AutonomousCommandKind = "status"
	AutonomousOnCommand     AutonomousCommandKind = "on"
	AutonomousOffCommand    AutonomousCommandKind = "off"
)

type ParsedAutonomousCommand struct {
	Kind   AutonomousCommandKind
	Config AgentAutonomousConfig
}

func parseBudgetValue(flag, value string, unlimited bool) (uint64, error) {
	if unlimited && strings.ToLower(value) == "unlimited" {
		return UnlimitedAutonomousLimit, nil
	}
	v := strings.NewReplacer(",", "", "_", "").Replace(value)
	n, e := strconv.ParseUint(v, 10, 64)
	if e != nil || n == 0 {
		suffix := ""
		if unlimited {
			suffix = ` or "unlimited"`
		}
		return 0, fmt.Errorf("--%s must be a positive integer%s. %s", flag, suffix, AutonomousBudgetUsage)
	}
	return n, nil
}
func ParseAutonomousCommand(args string) (ParsedAutonomousCommand, error) {
	t := ParseCommandArgs(args)
	if len(t) == 0 || strings.EqualFold(t[0], "status") {
		if len(t) > 1 {
			return ParsedAutonomousCommand{}, fmt.Errorf("Unexpected autonomous argument: %s. %s", t[1], AutonomousBudgetUsage)
		}
		return ParsedAutonomousCommand{Kind: AutonomousStatusCommand}, nil
	}
	switch strings.ToLower(t[0]) {
	case "off", "disable", "disabled":
		if len(t) > 1 {
			return ParsedAutonomousCommand{}, fmt.Errorf("Unexpected autonomous argument: %s. %s", t[1], AutonomousBudgetUsage)
		}
		return ParsedAutonomousCommand{Kind: AutonomousOffCommand}, nil
	case "on", "enable", "enabled":
	default:
		return ParsedAutonomousCommand{}, fmt.Errorf("%s", AutonomousBudgetUsage)
	}
	cfg := AgentAutonomousConfig{}
	gates := AgentAutonomousGateConfig{}
	var cmds []string
	seenBudget := false
	for i := 1; i < len(t); i++ {
		raw := t[i]
		if !strings.HasPrefix(raw, "--") {
			return ParsedAutonomousCommand{}, fmt.Errorf("Unexpected autonomous argument: %s. %s", raw, AutonomousBudgetUsage)
		}
		flag, val, has := strings.Cut(raw, "=")
		flag = strings.TrimPrefix(flag, "--autonomous-")
		flag = strings.TrimPrefix(flag, "--")
		if !has {
			if i+1 >= len(t) || strings.HasPrefix(t[i+1], "--") {
				return ParsedAutonomousCommand{}, fmt.Errorf("Missing value for --%s. %s", flag, AutonomousBudgetUsage)
			}
			i++
			val = t[i]
		}
		if val == "" {
			return ParsedAutonomousCommand{}, fmt.Errorf("Missing value for --%s. %s", flag, AutonomousBudgetUsage)
		}
		switch flag {
		case "gate":
			cmds = append(cmds, val)
		case "gate-retries", "gate-timeout-ms":
			n, e := parseBudgetValue(flag, val, false)
			if e != nil {
				return ParsedAutonomousCommand{}, e
			}
			if flag == "gate-retries" {
				gates.MaxRetries = &n
			} else {
				gates.TimeoutMS = &n
			}
		case "max-continuations", "max-turns", "max-tokens", "timeout-ms":
			n, e := parseBudgetValue(flag, val, true)
			if e != nil {
				return ParsedAutonomousCommand{}, e
			}
			seenBudget = true
			switch flag {
			case "max-continuations":
				cfg.MaxContinuations = &n
			case "max-turns":
				cfg.MaxTurns = &n
			case "max-tokens":
				cfg.MaxTokens = &n
			case "timeout-ms":
				cfg.TimeoutMS = &n
			}
		case "subagent-keep-alive-ms":
			n, e := parseBudgetValue(flag, val, false)
			if val == "0" {
				n, e = 0, nil
			}
			if e != nil || n > MaxSubagentKeepAliveMS {
				return ParsedAutonomousCommand{}, fmt.Errorf("--subagent-keep-alive-ms must be 0 or a positive integer up to %d. %s", MaxSubagentKeepAliveMS, AutonomousBudgetUsage)
			}
			cfg.SubagentKeepAliveMS = &n
		default:
			return ParsedAutonomousCommand{}, fmt.Errorf("Unknown autonomous budget flag: --%s. %s", flag, AutonomousBudgetUsage)
		}
	}
	if len(cmds) > 0 {
		gates.Commands = cmds
	}
	if gates.Commands != nil || gates.MaxRetries != nil || gates.TimeoutMS != nil {
		cfg.Gates = &gates
	}
	if seenBudget {
		if cfg.MaxContinuations == nil {
			v := UnlimitedAutonomousLimit
			cfg.MaxContinuations = &v
		}
		if cfg.MaxTurns == nil {
			v := UnlimitedAutonomousLimit
			cfg.MaxTurns = &v
		}
		if cfg.MaxTokens == nil {
			v := UnlimitedAutonomousLimit
			cfg.MaxTokens = &v
		}
		if cfg.TimeoutMS == nil {
			v := UnlimitedAutonomousLimit
			cfg.TimeoutMS = &v
		}
	}
	return ParsedAutonomousCommand{Kind: AutonomousOnCommand, Config: cfg}, nil
}

func formatAutonomousCount(value uint64) string {
	if value == UnlimitedAutonomousLimit {
		return "unlimited"
	}
	s := strconv.FormatUint(value, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
func FormatAutonomousStatus(status AgentAutonomousStatus) string {
	state := "off"
	if status.Enabled {
		state = "on"
	}
	elapsed := uint64(0)
	if status.StartedAt != nil {
		now := nowMillis()
		if now >= *status.StartedAt {
			elapsed = (now - *status.StartedAt) / 1000
		}
	}
	gates := "none"
	if len(status.Gates.Commands) > 0 {
		quoted := make([]string, len(status.Gates.Commands))
		for i, c := range status.Gates.Commands {
			quoted[i] = strconv.Quote(c)
		}
		gates = strings.Join(quoted, ", ")
	}
	budget := "unlimited"
	if status.Limits.TimeoutMS != UnlimitedAutonomousLimit {
		budget = formatAutonomousCount(status.Limits.TimeoutMS/1000) + "s"
	}
	keep := "off"
	if status.SubagentKeepAliveMS != nil && *status.SubagentKeepAliveMS > 0 {
		if *status.SubagentKeepAliveMS >= 60000 {
			keep = formatAutonomousCount(*status.SubagentKeepAliveMS/60000) + "m"
		} else {
			keep = formatAutonomousCount(*status.SubagentKeepAliveMS) + "ms"
		}
	}
	return fmt.Sprintf("[autonomous-status: %s]\n\nContinuations: %s/%s. Turns: %s/%s. Tokens: %s/%s. Time: %ds/%s. Gates: %s. Subagent keep-alive: %s.", state, formatAutonomousCount(status.ContinuationsUsed), formatAutonomousCount(status.Limits.MaxContinuations), formatAutonomousCount(status.TurnsUsed), formatAutonomousCount(status.Limits.MaxTurns), formatAutonomousCount(status.TokensUsed), formatAutonomousCount(status.Limits.MaxTokens), elapsed, budget, gates, keep)
}
