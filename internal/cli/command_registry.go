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
	{[]string{"help"}, "help [command]", "Show command help", "", nil, nil},
	{[]string{"agents"}, "agents", "Search and open sessions", "", nil, nil},
	{[]string{"list"}, "list [--all] [--json]", "List agents", "", []string{"-a, --all  Include saved agents", "--json  Print JSON"}, nil},
	{[]string{"sessions"}, "sessions [--all] [--json]", "Show agent status, activity, and usage", "", nil, nil},
	{[]string{"stop"}, "stop <agent> [--json]", "Stop an agent", "", nil, nil},
	{[]string{"schedule"}, "schedule <list|add|cancel>", "Manage scheduled prompts", "", nil, nil},
	{[]string{"status"}, "status [--json]", "Show background service status", "", nil, nil},
	{[]string{"doctor"}, "doctor [--fix] [--json]", "Inspect and safely clean up background services", "", nil, nil},
	{[]string{"shutdown"}, "shutdown [--force] [--json]", "Stop every agent and background service", "", nil, nil},
	{[]string{"mcp"}, "mcp <add|list|get|remove>", "Manage user MCP servers", "", nil, nil},
	{[]string{"model"}, "model list [search]", "Inspect available models", "", nil, nil},
	{[]string{"config"}, "config", "Configure package resources", "", nil, nil},
	{[]string{"factory"}, "factory <list|import|export>", "Share and run factory machines", "", nil, nil},
	{[]string{"web"}, "web [--port <n>] [--host <ip>] [--open]", "Serve the browser UI for the running daemon", "", nil, nil},
	{[]string{"prompt"}, "prompt [--json]", "Print the assembled system prompt", "", nil, nil},
	{[]string{"skills"}, "skills [--json]", "List discovered skills", "", nil, nil},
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
	fmt.Fprintln(&b, "beehive - AI coding assistant\n\nUsage: beehive [options] [message...]\n\nCommands:")
	for _, s := range CommandSpecs {
		if len(s.Path) == 1 {
			fmt.Fprintf(&b, "  %-12s %s\n", s.Path[0], s.Summary)
		}
	}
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
