package cli

import (
	"fmt"
	"strings"
)

type CommandSpec struct {
	Path              []string
	Usage, Summary    string
	Description       string
	Options, Examples []string
}

var CommandSpecs = []CommandSpec{
	{Path: []string{"help"}, Usage: "help [command]", Summary: "Show command help"},
	{Path: []string{"agents"}, Usage: "agents", Summary: "Search and open sessions"},
	{Path: []string{"list"}, Usage: "list [--all] [--json]", Summary: "List agents", Options: []string{"-a, --all  Include saved agents", "--json      Print JSON"}},
	{Path: []string{"sessions"}, Usage: "sessions [--all] [--json]", Summary: "Show agent status, activity, and usage", Options: []string{"-a, --all  Include saved agents", "--json      Print JSON"}},
	{Path: []string{"attach"}, Usage: "attach <agent>", Summary: "Attach the interactive UI to an agent"},
	{Path: []string{"stop"}, Usage: "stop <agent> [--json]", Summary: "Stop an agent"},
	{Path: []string{"rename"}, Usage: "rename <agent> <name> [--json]", Summary: "Rename an agent"},
	{Path: []string{"send"}, Usage: "send [--from <agent>] <agent> <message>", Summary: "Send a message to an agent", Options: []string{"--from <agent>  Identify the sending agent", "--steer         Deliver as steering when the agent is busy", "--follow-up     Queue the message after the current turn", "--json          Print JSON"}},
	{Path: []string{"schedule"}, Usage: "schedule <list|add|cancel>", Summary: "Manage prompts that run later or on a recurring schedule"},
	{Path: []string{"schedule", "list"}, Usage: "schedule list [--all] [agent] [--json]", Summary: "List scheduled prompts"},
	{Path: []string{"schedule", "add"}, Usage: "schedule add <agent> <schedule> -- <message>", Summary: "Schedule a prompt", Description: "The schedule may be a cron expression or a supported one-time schedule.", Examples: []string{"schedule add worker \"0 9 * * 1-5\" -- \"Check open work\""}},
	{Path: []string{"schedule", "cancel"}, Usage: "schedule cancel <job-id>", Summary: "Cancel a scheduled prompt"},
	{Path: []string{"status"}, Usage: "status [--json]", Summary: "Show background service status"},
	{Path: []string{"telemetry"}, Usage: "telemetry [status|on|off]", Summary: "Show or change usage telemetry", Description: "Usage and performance metrics stay on this machine and are never sent anywhere; they never include prompts, responses, tool content, file paths, or repository data. status (the default) shows whether telemetry is on and why, and the installation id; on and off save the choice in settings."},
	{Path: []string{"doctor"}, Usage: "doctor [--fix] [--json]", Summary: "Inspect and safely clean up background services", Options: []string{"--fix   Remove stale sockets and stop idle orphaned services", "--json  Print JSON"}},
	{Path: []string{"incident"}, Usage: "incident [--since <time>] [--until <time>] [--session <id>]", Summary: "Reconstruct a daemon incident from its logs", Description: "Summarizes the daemon logs for a time window into an operator timeline: supervisor and worker events, session anomalies, and recovery actions. Times without a timezone are read as UTC, matching the log; the default window is the last 24 hours.", Options: []string{"--since <time>  Window start (ISO date/time, date, or HH:MM today; default: 24h ago)", "--until <time>  Window end (default: now)", "--session <id>  Only events naming this session id, worker id, or session name (prefix match)"}, Examples: []string{"incident --since \"2026-09-16T20:02\" --until \"2026-09-16T20:21\"", "incident --session 2339fb7da605"}},
	{Path: []string{"shutdown"}, Usage: "shutdown [--force] [--json]", Summary: "Stop every agent and background service", Description: "Without --force, an interactive confirmation is required. --force also kills unresponsive workers.", Options: []string{"--force  Skip confirmation and kill unresponsive processes", "--json   Print JSON"}},
	{Path: []string{"mcp"}, Usage: "mcp <add|list|get|remove>", Summary: "Manage user MCP servers"},
	{Path: []string{"mcp", "add"}, Usage: "mcp add <name> --url <url> [--bearer-token-env-var <env>|--oauth] [--force]", Summary: "Add an HTTP or stdio MCP server", Description: "For stdio, use: mcp add <name> [--cwd <dir>] [--env CHILD=SOURCE] -- <command> [args...]"},
	{Path: []string{"mcp", "list"}, Usage: "mcp list", Summary: "List user MCP servers"},
	{Path: []string{"mcp", "get"}, Usage: "mcp get <name>", Summary: "Show a user MCP server"},
	{Path: []string{"mcp", "remove"}, Usage: "mcp remove <name>", Summary: "Remove a user MCP server"},
	{Path: []string{"package"}, Usage: "package <install|remove|list|update>", Summary: "Manage capability packages", Description: "Packages can provide skills and prompts."},
	{Path: []string{"package", "install"}, Usage: "package install <source> [--local]", Summary: "Install a capability package", Options: []string{"--local  Install into the current project instead of the user configuration"}},
	{Path: []string{"package", "remove"}, Usage: "package remove <source> [--local]", Summary: "Remove a capability package", Options: []string{"--local  Remove from the current project configuration"}},
	{Path: []string{"package", "list"}, Usage: "package list", Summary: "List installed capability packages"},
	{Path: []string{"package", "update"}, Usage: "package update [source]", Summary: "Update capability packages"},
	{Path: []string{"model"}, Usage: "model list [search]", Summary: "Inspect available models"},
	{Path: []string{"model", "list"}, Usage: "model list [search]", Summary: "List available models"},
	{Path: []string{"session"}, Usage: "session export <file> [output]", Summary: "Manage saved sessions"},
	{Path: []string{"session", "export"}, Usage: "session export <file> [output]", Summary: "Export a saved session to HTML"},
	{Path: []string{"config"}, Usage: "config", Summary: "Configure package resources"},
	{Path: []string{"factory"}, Usage: "factory <list|import|export>", Summary: "Share and run factory machines from the machine library", Description: "Machines are MACHINE.md templates (frontmatter plus a fenced machine-spec block) resolved from the bundled library shipped inside the runtime, then from the personal library under the agent dir. Run one with `await rlm.factory.run(\"<name>\")` from a session."},
	{Path: []string{"factory", "list"}, Usage: "factory list [--json]", Summary: "List the machine library", Description: "Lists the bundled machines and the personal machines with their descriptions; files that fail the parser skip with a warning.", Options: []string{"--json  Print JSON"}},
	{Path: []string{"factory", "import"}, Usage: "factory import <path> [--json]", Summary: "Validate and import a MACHINE.md into the personal library", Description: "The machine's spec passes the kernel's write-time validator; an invalid spec never persists and the exact errors print verbatim.", Options: []string{"--json  Print JSON"}},
	{Path: []string{"factory", "export"}, Usage: "factory export <name> --out <path> [--json]", Summary: "Export a machine to a MACHINE.md file", Description: "Resolves the library machine named <name> (bundled first, then the personal library) and copies its MACHINE.md to the output path; an existing target is refused, never overwritten.", Options: []string{"--out <path>  Destination MACHINE.md path", "--json        Print JSON"}, Examples: []string{"factory export review-sweep --out shared-review-sweep.MACHINE.md"}},
	{Path: []string{"web"}, Usage: "web [--port <n>] [--host <ip>] [--open]", Summary: "Serve the browser UI for the running daemon", Description: "Starts a local web server (127.0.0.1 by default) that mirrors the TUI in a browser. The printed URL carries a per-launch access token; open that URL, not the bare address.", Options: []string{"--port <n>   Listen port (default 7878, or a free port when busy)", "--host <ip>  Listen address (default 127.0.0.1)", "--open       Open the URL in the default browser"}},
	{Path: []string{"prompt"}, Usage: "prompt [--model <selector>] [--cwd <dir>] [--json]", Summary: "Print the assembled system prompt with its layer breakdown", Description: "Assembles the effective system prompt the way a fresh root session does and prints the per-layer breakdown (cached static layers, then the dynamic tail) followed by the full prompt text.", Options: []string{"--model <selector>  Preview the per-model additions (model-prompts.toml) for a selector", "--cwd <dir>         Assemble for this working directory (default: current)", "--json              Print segments and prompt as JSON"}},
	{Path: []string{"skills"}, Usage: "skills [--cwd <dir>] [--json]", Summary: "List discovered skills and why each is or is not active", Description: "Resolves skills the way a fresh root session does and prints each discovered skill with its state: active, hidden (callable via /skill:<name>), shadowed by another skill, ignored because a bundled skill has the same name, disabled, invalid, or active as markdown without its project Python code.", Options: []string{"--cwd <dir>  Resolve for this working directory (default: current)", "--json       Print the skills as JSON"}},
}

var RemovedCommandNames = []string{"app", "daemon", "install", "manage", "remove", "uninstall"}

func PublicCommandNames() []string {
	var out []string
	for _, s := range CommandSpecs {
		if len(s.Path) == 1 {
			out = append(out, s.Path[0])
		}
	}
	return out
}
func GetCommandSpec(path []string) *CommandSpec {
	for i := range CommandSpecs {
		if strings.Join(path, " ") == strings.Join(CommandSpecs[i].Path, " ") {
			return &CommandSpecs[i]
		}
	}
	return nil
}
func GetChildCommandSpecs(path []string) []CommandSpec {
	var out []CommandSpec
	for _, s := range CommandSpecs {
		if len(s.Path) == len(path)+1 && strings.Join(s.Path[:len(path)], " ") == strings.Join(path, " ") {
			out = append(out, s)
		}
	}
	return out
}
func FormatTopLevelHelp() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s - AI coding assistant with a Python REPL tool\n\nUsage:\n  %s [options] [@files...] [message...]\n  %s <command> [args...]\n\nOptions:\n", AppName, AppName, AppName)
	groups := []struct {
		heading string
		options [][2]string
	}{
		{heading: "Run options", options: [][2]string{
			{"-p, --print", "Print a response and exit"},
			{"--mode <text|json|rpc|acp|daemon>", "Select the output mode (default: text)"},
			{"--cwd <dir>", "Use a specific working directory"},
			{"--offline", "Disable startup network operations"},
			{"--verbose", "Force verbose startup"},
			{"--daemon-socket <path>", "Use a specific daemon socket"},
		}},
		{heading: "Model options", options: [][2]string{
			{"--provider <name>", "Select a model provider"},
			{"--model <id>", "Select a model"},
			{"--api-key <key>", "Use an API key for this run"},
			{"--models <patterns>", "Set comma-separated models for cycling"},
			{"--thinking <level>", "Set reasoning: off, minimal, low, medium, high, xhigh, max"},
		}},
		{heading: "Session options", options: [][2]string{
			{"-c, --continue", "Continue the previous session"},
			{"-r, --resume [path|id]", "Open the agents view, or resume a saved session"},
			{"--fork <path|id>", "Fork a saved session into a new session"},
			{"--session-dir <dir>", "Use a custom session directory"},
			{"--no-session", "Do not save the session"},
			{"--goal <objective>", "Seed a persistent goal for a new root session"},
			{"--goal-token-budget <n>", "Set a positive token budget for --goal"},
		}},
		{heading: "Resource options", options: [][2]string{
			{"--skill <path>", "Load a skill (repeatable)"},
			{"-ns, --no-skills", "Disable skill discovery"},
			{"--prompt-template <path>", "Load a prompt template (repeatable)"},
			{"-np, --no-prompt-templates", "Disable prompt template discovery"},
			{"-nc, --no-context-files", "Disable AGENTS.md and CLAUDE.md discovery"},
		}},
		{heading: "Prompt options", options: [][2]string{
			{"--system-prompt <text>", "Replace the default system prompt"},
			{"--append-system-prompt <text>", "Append to the system prompt (repeatable)"},
			{"--", "Treat all following arguments as messages"},
		}},
		{heading: "Autonomous options", options: [][2]string{
			{"--autonomous", "Continue until gates pass or a limit is reached"},
			{"--autonomous-gate <command>", "Run a completion gate (repeatable)"},
			{"--autonomous-gate-retries <n>", "Set positive retries per failed gate (default: 3)"},
			{"--autonomous-gate-timeout-ms <n>", "Set positive per-gate timeout in ms (default: 300000)"},
			{"--autonomous-max-continuations <n>", "Set positive follow-up limit (default: 3)"},
			{"--autonomous-max-turns <n>", "Set positive assistant-turn limit (default: 12)"},
			{"--autonomous-max-tokens <n>", "Set positive token limit (default: 80000)"},
			{"--autonomous-timeout-ms <n>", "Set positive wall-clock limit in ms (default: 1800000)"},
		}},
		{heading: "Help", options: [][2]string{
			{"-v, --version", "Show version and exit"},
			{"-h, --help", "Show this help"},
		}},
	}
	for _, group := range groups {
		width := 0
		for _, item := range group.options {
			if n := len([]rune(item[0])); n > width {
				width = n
			}
		}
		fmt.Fprintf(&b, "%s:\n", group.heading)
		for _, item := range group.options {
			fmt.Fprintf(&b, "  %s  %s\n", PadEnd(item[0], width), item[1])
		}
		if group.heading != "Help" {
			b.WriteByte('\n')
		}
	}
	commands := make([]CommandSpec, 0)
	width := 0
	for _, spec := range CommandSpecs {
		if len(spec.Path) == 1 {
			commands = append(commands, spec)
			if n := len([]rune(spec.Path[0])); n > width {
				width = n
			}
		}
	}
	b.WriteString("Commands:\n")
	for _, spec := range commands {
		fmt.Fprintf(&b, "  %s  %s\n", PadEnd(spec.Path[0], width), spec.Summary)
	}
	fmt.Fprintf(&b, "\nRun \"%s help <command>\" for command details.", AppName)
	return b.String()
}

func FormatCommandHelp(path []string) string {
	spec := GetCommandSpec(path)
	if spec == nil {
		return ""
	}
	sections := []string{"Usage:\n  " + AppName + " " + spec.Usage, "", spec.Summary + "."}
	if spec.Description != "" {
		sections = append(sections, "", spec.Description)
	}
	children := GetChildCommandSpecs(path)
	if len(children) > 0 {
		width := 0
		for _, child := range children {
			n := len([]rune(child.Path[len(child.Path)-1]))
			if n > width {
				width = n
			}
		}
		sections = append(sections, "", "Commands:")
		for _, child := range children {
			sections = append(sections, "  "+PadEnd(child.Path[len(child.Path)-1], width)+"  "+child.Summary)
		}
	}
	if len(spec.Options) > 0 {
		sections = append(sections, "", "Options:")
		for _, option := range spec.Options {
			sections = append(sections, "  "+option)
		}
	}
	if len(spec.Examples) > 0 {
		sections = append(sections, "", "Examples:")
		for _, example := range spec.Examples {
			sections = append(sections, "  "+AppName+" "+example)
		}
	}
	return strings.Join(sections, "\n")
}

func FindCommandSuggestion(input string, candidates []string) string {
	best := ""
	distance := 999
	for _, v := range candidates {
		d := editDistance(input, v)
		limit := 1
		if n := len([]rune(input)); n > 3 {
			limit = max(2, n/3)
		}
		if d <= limit && d < distance {
			best, distance = v, d
		}
	}
	return best
}
func editDistance(a, b string) int {
	x, y := []rune(a), []rune(b)
	prev := make([]int, len(y)+1)
	for j := range prev {
		prev[j] = j
	}
	for i, r := range x {
		cur := make([]int, len(y)+1)
		cur[0] = i + 1
		for j, c := range y {
			cost := 0
			if r != c {
				cost = 1
			}
			cur[j+1] = min(cur[j]+1, prev[j+1]+1, prev[j]+cost)
		}
		prev = cur
	}
	return prev[len(y)]
}
func IsHelpCommandRequest(path []string) bool {
	if len(path) == 0 || GetCommandSpec(path) != nil {
		return true
	}
	for _, v := range RemovedCommandNames {
		if v == path[0] {
			return true
		}
	}
	if GetCommandSpec(path[:1]) != nil {
		return true
	}
	if len(path) > 1 {
		var children []string
		for _, s := range GetChildCommandSpecs(path[:len(path)-1]) {
			children = append(children, s.Path[len(s.Path)-1])
		}
		return FindCommandSuggestion(path[len(path)-1], children) != ""
	}
	return false
}
