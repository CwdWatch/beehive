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
	{Path: []string{"list"}, Usage: "list [--all] [--json]", Summary: "List agents"},
	{Path: []string{"sessions"}, Usage: "sessions [--all] [--json]", Summary: "Show agent status, activity, and usage"},
	{Path: []string{"attach"}, Usage: "attach <agent>", Summary: "Attach the interactive UI to an agent"},
	{Path: []string{"stop"}, Usage: "stop <agent> [--json]", Summary: "Stop an agent"},
	{Path: []string{"rename"}, Usage: "rename <agent> <name> [--json]", Summary: "Rename an agent"},
	{Path: []string{"send"}, Usage: "send [--from <agent>] <agent> <message>", Summary: "Send a message to an agent"},
	{Path: []string{"schedule"}, Usage: "schedule <list|add|cancel>", Summary: "Manage prompts that run later or on a recurring schedule"},
	{Path: []string{"schedule", "list"}, Usage: "schedule list [--all] [agent] [--json]", Summary: "List scheduled prompts"},
	{Path: []string{"schedule", "add"}, Usage: "schedule add <agent> <schedule> -- <message>", Summary: "Schedule a prompt"},
	{Path: []string{"schedule", "cancel"}, Usage: "schedule cancel <job-id>", Summary: "Cancel a scheduled prompt"},
	{Path: []string{"status"}, Usage: "status [--json]", Summary: "Show background service status"},
	{Path: []string{"telemetry"}, Usage: "telemetry [status|on|off]", Summary: "Show or change usage telemetry"},
	{Path: []string{"doctor"}, Usage: "doctor [--fix] [--json]", Summary: "Inspect and safely clean up background services"},
	{Path: []string{"incident"}, Usage: "incident [--since <time>] [--until <time>] [--session <id>]", Summary: "Reconstruct a daemon incident from its logs"},
	{Path: []string{"shutdown"}, Usage: "shutdown [--force] [--json]", Summary: "Stop every agent and background service"},
	{Path: []string{"mcp"}, Usage: "mcp <add|list|get|remove>", Summary: "Manage user MCP servers"},
	{Path: []string{"mcp", "add"}, Usage: "mcp add <name> --url <url> [--bearer-token-env-var <env>|--oauth] [--force]", Summary: "Add an HTTP or stdio MCP server"},
	{Path: []string{"mcp", "list"}, Usage: "mcp list", Summary: "List user MCP servers"},
	{Path: []string{"mcp", "get"}, Usage: "mcp get <name>", Summary: "Show a user MCP server"},
	{Path: []string{"mcp", "remove"}, Usage: "mcp remove <name>", Summary: "Remove a user MCP server"},
	{Path: []string{"package"}, Usage: "package <install|remove|list|update>", Summary: "Manage capability packages"},
	{Path: []string{"package", "install"}, Usage: "package install <source> [--local]", Summary: "Install a capability package"},
	{Path: []string{"package", "remove"}, Usage: "package remove <source> [--local]", Summary: "Remove a capability package"},
	{Path: []string{"package", "list"}, Usage: "package list", Summary: "List installed capability packages"},
	{Path: []string{"package", "update"}, Usage: "package update [source]", Summary: "Update capability packages"},
	{Path: []string{"model"}, Usage: "model list [search]", Summary: "Inspect available models"},
	{Path: []string{"model", "list"}, Usage: "model list [search]", Summary: "List available models"},
	{Path: []string{"session"}, Usage: "session export <file> [output]", Summary: "Manage saved sessions"},
	{Path: []string{"session", "export"}, Usage: "session export <file> [output]", Summary: "Export a saved session to HTML"},
	{Path: []string{"config"}, Usage: "config", Summary: "Configure package resources"},
	{Path: []string{"factory"}, Usage: "factory <list|import|export>", Summary: "Share and run factory machines from the machine library"},
	{Path: []string{"factory", "list"}, Usage: "factory list [--json]", Summary: "List the machine library"},
	{Path: []string{"factory", "import"}, Usage: "factory import <path> [--json]", Summary: "Validate and import a MACHINE.md into the personal library"},
	{Path: []string{"factory", "export"}, Usage: "factory export <name> --out <path> [--json]", Summary: "Export a machine to a MACHINE.md file"},
	{Path: []string{"web"}, Usage: "web [--port <n>] [--host <ip>] [--open]", Summary: "Serve the browser UI for the running daemon"},
	{Path: []string{"prompt"}, Usage: "prompt [--model <selector>] [--cwd <dir>] [--json]", Summary: "Print the assembled system prompt with its layer breakdown"},
	{Path: []string{"skills"}, Usage: "skills [--cwd <dir>] [--json]", Summary: "List discovered skills and why each is or is not active"},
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
	fmt.Fprintln(&b, "beehive - AI coding assistant with a Python REPL tool\n\nUsage:\n  beehive [options] [@files...] [message...]\n  beehive <command> [args...]\n\nOptions:")
	groups := [][][2]string{
		{{"-p, --print", "Print a response and exit"}, {"--mode <text|json|rpc|acp|daemon>", "Select the output mode"}, {"--cwd <dir>", "Use a specific working directory"}, {"--offline", "Disable startup network operations"}, {"--verbose", "Force verbose startup"}, {"--daemon-socket <path>", "Use a specific daemon socket"}},
		{{"--provider <name>", "Select a model provider"}, {"--model <id>", "Select a model"}, {"--api-key <key>", "Use an API key"}, {"--models <patterns>", "Set comma-separated models"}, {"--thinking <level>", "Set reasoning level"}},
		{{"-c, --continue", "Continue the previous session"}, {"-r, --resume [path|id]", "Resume a saved session"}, {"--fork <path|id>", "Fork a saved session"}, {"--session-dir <dir>", "Use a custom session directory"}, {"--no-session", "Do not save the session"}, {"--goal <objective>", "Seed a persistent goal"}},
		{{"--skill <path>", "Load a skill"}, {"-ns, --no-skills", "Disable skill discovery"}, {"--prompt-template <path>", "Load a prompt template"}, {"-np, --no-prompt-templates", "Disable prompt template discovery"}, {"-nc, --no-context-files", "Disable context-file discovery"}},
		{{"--system-prompt <text>", "Replace the system prompt"}, {"--append-system-prompt <text>", "Append to the system prompt"}, {"--", "Treat remaining arguments as messages"}},
		{{"-v, --version", "Show version and exit"}, {"-h, --help", "Show this help"}},
	}
	for _, g := range groups {
		width := 0
		for _, v := range g {
			if len(v[0]) > width {
				width = len(v[0])
			}
		}
		for _, v := range g {
			fmt.Fprintf(&b, "  %-*s  %s\n", width, v[0], v[1])
		}
		fmt.Fprintln(&b)
	}
	fmt.Fprintln(&b, "Commands:")
	for _, sp := range CommandSpecs {
		if len(sp.Path) == 1 {
			fmt.Fprintf(&b, "  %-12s %s\n", sp.Path[0], sp.Summary)
		}
	}
	fmt.Fprintln(&b, "\nRun \"beehive help <command>\" for command details.")
	return b.String()
}
func FormatCommandHelp(path []string) string {
	s := GetCommandSpec(path)
	if s == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Usage:\n  beehive %s\n\n%s.\n", s.Usage, s.Summary)
	if s.Description != "" {
		fmt.Fprintf(&b, "\n%s\n", s.Description)
	}
	if len(s.Options) > 0 {
		fmt.Fprintln(&b, "\nOptions:")
		for _, o := range s.Options {
			fmt.Fprintf(&b, "  %s\n", o)
		}
	}
	return b.String()
}

func FindCommandSuggestion(input string, candidates []string) string {
	best := ""
	distance := 999
	for _, v := range candidates {
		d := editDistance(input, v)
		limit := 1
		if len([]rune(input)) > 5 {
			limit = 2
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
