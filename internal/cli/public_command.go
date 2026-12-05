package cli

import (
	"fmt"
	"os"
	"strings"
)

type PublicCommandResult struct {
	Handled            bool
	Args               []string
	ExplicitAgentsView bool
	AttachAgent        *string
	ExitCode           *int
}

func continueWith(args []string) PublicCommandResult { return PublicCommandResult{Args: args} }
func handled() PublicCommandResult                   { return PublicCommandResult{Handled: true} }
func handledWithExit(code int) PublicCommandResult {
	return PublicCommandResult{Handled: true, ExitCode: &code}
}
func handledFailed() PublicCommandResult { return handledWithExit(1) }
func fail(message string, hint *string) PublicCommandResult {
	fmt.Fprintln(os.Stderr, "Error:", message)
	if hint != nil {
		fmt.Fprintln(os.Stderr, *hint)
	}
	return handledFailed()
}
func getCommandPath(args []string) []string {
	path := []string{}
	for _, arg := range args {
		candidate := append(append([]string{}, path...), arg)
		if GetCommandSpec(candidate) == nil {
			break
		}
		path = candidate
	}
	return path
}
func rejectRemovedCommand(args []string) PublicCommandResult {
	command := ""
	if len(args) > 0 {
		command = args[0]
	}
	replacement := ""
	switch command {
	case "daemon":
		replacement = "Run \"beehive help\" to see the agent commands."
	case "install":
		replacement = "Use \"beehive package install\"."
	case "remove", "uninstall":
		replacement = "Use \"beehive package remove\"."
	case "manage":
		replacement = "Use \"beehive agents\"."
	}
	var hint *string
	if replacement != "" {
		hint = &replacement
	}
	shown := args
	if len(shown) > 2 {
		shown = shown[:2]
	}
	return fail("Unknown command: "+strings.Join(shown, " "), hint)
}
func printRequestedHelp(path []string) PublicCommandResult {
	if len(path) == 0 {
		fmt.Println(FormatTopLevelHelp())
		return handled()
	}
	if containsString(RemovedCommandNames, path[0]) {
		return rejectRemovedCommand(path)
	}
	if h := FormatCommandHelp(path); h != "" {
		fmt.Println(h)
		return handled()
	}
	parent := path[:len(path)-1]
	var children []string
	for _, s := range GetChildCommandSpecs(parent) {
		children = append(children, s.Path[len(s.Path)-1])
	}
	msg := "Unknown command: " + strings.Join(path, " ")
	var hint *string
	if suggestion := FindCommandSuggestion(path[len(path)-1], children); suggestion != "" {
		v := fmt.Sprintf("Did you mean \"%s help %s\"?", AppName, strings.Join(append(append([]string{}, parent...), suggestion), " "))
		hint = &v
	}
	return fail(msg, hint)
}
func parseBooleanOptions(args, allowed []string, command string) (map[string]bool, bool) {
	out := map[string]bool{}
	for _, a := range args {
		if !containsString(allowed, a) {
			h := fmt.Sprintf("Run \"%s help %s\" for usage.", AppName, command)
			fail("Unknown option for "+command+": "+a, &h)
			return nil, false
		}
		out[a] = true
	}
	return out, true
}
func hasPositionalArguments(args []string) bool {
	p := ParseArgs(args)
	return len(p.Messages) > 0 || len(p.FileArgs) > 0
}
func hasConflictingAttachOption(args []string) bool {
	for _, a := range args {
		if a == "--resume" || a == "-r" || strings.HasPrefix(a, "--resume=") || a == "--continue" || a == "-c" || a == "--fork" {
			return true
		}
	}
	return false
}
func handlePublicCommand(args []string) PublicCommandResult {
	commands, removed := map[string]bool{}, map[string]bool{}
	for _, v := range PublicCommandNames() {
		commands[v] = true
	}
	for _, v := range RemovedCommandNames {
		removed[v] = true
	}
	args = RotateGlobalFlagsBeforeCommand(args, commands, removed)
	if len(args) > 0 && args[0] == "help" {
		p := ExtractHelpCommandPath(args, 1)
		if IsHelpCommandRequest(p) {
			return printRequestedHelp(p)
		}
	}
	if len(args) == 0 {
		return continueWith(args)
	}
	command := args[0]
	if removed[command] {
		return rejectRemovedCommand(args)
	}
	if !commands[command] {
		return continueWith(args)
	}
	sep := -1
	for i, a := range args {
		if a == "--" {
			sep = i
			break
		}
	}
	for i, a := range args {
		if i > 0 && (sep < 0 || i < sep) && (a == "--help" || a == "-h") {
			return printRequestedHelp(getCommandPath(args[:i]))
		}
	}
	rest := args[1:]
	switch command {
	case "agents":
		return PublicCommandResult{Args: rest, ExplicitAgentsView: true}
	case "attach":
		if len(rest) == 0 || strings.HasPrefix(rest[0], "-") || hasPositionalArguments(rest[1:]) {
			return fail("Usage: beehive attach <agent>", nil)
		}
		if hasConflictingAttachOption(rest[1:]) {
			return fail("attach cannot be combined with --resume, --continue, or --fork.", nil)
		}
		a := rest[0]
		return PublicCommandResult{Args: append([]string{"--resume", a}, rest[1:]...), AttachAgent: &a}
	case "list", "sessions", "stop", "rename", "send", "schedule":
		c := command
		if c == "stop" {
			c = "kill"
		}
		if c == "schedule" {
			c = "cron"
		}
		code := RunDaemonCommandCLI(c, rest)
		return handledWithExit(code)
	case "mcp":
		return handledWithExit(RunMCPManagementCommand(rest))
	case "factory":
		return handledWithExit(RunFactoryCommand(rest))
	case "incident":
		return handledWithExit(RunIncident(rest))
	case "shutdown":
		return handledWithExit(RunShutdown(rest))
	case "model":
		return continueWith(append([]string{"--list-models"}, rest...))
	case "session":
		return continueWith(append([]string{"--export"}, rest...))
	case "config":
		if len(rest) > 0 {
			return fail("Usage: beehive config", nil)
		}
		return continueWith(args)
	case "web":
		return handledWithExit(runWeb(rest))
	case "prompt":
		return handledWithExit(RunPromptCommand(rest))
	case "skills":
		return handledWithExit(RunSkillsCommand(rest))
	}
	return continueWith(args)
}
