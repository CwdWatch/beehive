package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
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
func runInternalAgentCommand(command string, args []string) PublicCommandResult {
	if err := RunDaemonCommand(command, args); err != nil {
		return fail(err.Error(), nil)
	}
	return handled()
}

func runNestedAgentCommand(parent, internalCommand string, args []string) PublicCommandResult {
	children := make([]string, 0)
	for _, spec := range GetChildCommandSpecs([]string{parent}) {
		children = append(children, spec.Path[len(spec.Path)-1])
	}
	if len(args) == 0 {
		hint := fmt.Sprintf("Run \"%s help %s\" for usage.", AppName, parent)
		return fail("Missing "+parent+" command.", &hint)
	}
	subcommand := args[0]
	if !containsString(children, subcommand) {
		hint := fmt.Sprintf("Run \"%s help %s\" for usage.", AppName, parent)
		if suggestion := FindCommandSuggestion(subcommand, children); suggestion != "" {
			hint = fmt.Sprintf("Did you mean \"%s %s %s\"?", AppName, parent, suggestion)
		}
		return fail(fmt.Sprintf("Unknown %s command: %s", parent, subcommand), &hint)
	}
	if parent == "schedule" && !validateScheduleArgs(args) {
		return handledFailed()
	}
	return runInternalAgentCommand(internalCommand, args)
}

func validateScheduleArgs(args []string) bool {
	subcommand := args[0]
	if subcommand == "list" {
		agentCount := 0
		for _, arg := range args[1:] {
			if arg == "--all" || arg == "-a" || arg == "--json" {
				continue
			}
			if strings.HasPrefix(arg, "-") {
				fail("Usage: beehive schedule list [--all] [agent] [--json]", nil)
				return false
			}
			agentCount++
			if agentCount > 1 {
				fail("Usage: beehive schedule list [--all] [agent] [--json]", nil)
				return false
			}
		}
		return true
	}
	if subcommand == "cancel" {
		operands := make([]string, 0)
		for _, arg := range args[1:] {
			if arg != "--json" {
				operands = append(operands, arg)
			}
		}
		if len(operands) == 1 && !strings.HasPrefix(operands[0], "-") {
			return true
		}
		fail("Usage: beehive schedule cancel <job-id>", nil)
		return false
	}
	return true
}

func requireOperandCount(args []string, minimum int, maximum *int, command string) bool {
	operands := 0
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--json":
			continue
		case "--socket", "--daemon-socket":
			i++
			continue
		}
		if strings.HasPrefix(arg, "-") {
			usage := command
			if spec := GetCommandSpec([]string{command}); spec != nil {
				usage = spec.Usage
			}
			fail(fmt.Sprintf("Usage: %s %s", AppName, usage), nil)
			return false
		}
		operands++
	}
	if operands >= minimum && (maximum == nil || operands <= *maximum) {
		return true
	}
	usage := command
	if spec := GetCommandSpec([]string{command}); spec != nil {
		usage = spec.Usage
	}
	fail(fmt.Sprintf("Usage: %s %s", AppName, usage), nil)
	return false
}

func runStatus(args []string) PublicCommandResult {
	options, ok := parseBooleanOptions(args, []string{"--json"}, "status")
	if !ok {
		return handledFailed()
	}
	RunPs(options["--json"], CurrentStateRoot())
	return handled()
}

func runDoctor(args []string) PublicCommandResult {
	options, ok := parseBooleanOptions(args, []string{"--fix", "--json"}, "doctor")
	if !ok {
		return handledFailed()
	}
	if options["--fix"] {
		RunReap(options["--json"], CurrentStateRoot())
	} else {
		RunPs(options["--json"], CurrentStateRoot())
	}
	return handled()
}

func runTelemetry(args []string) PublicCommandResult {
	usage := func() PublicCommandResult {
		return fail(fmt.Sprintf("Usage: %s telemetry [status|on|off]", AppName), nil)
	}
	if len(args) > 1 {
		return usage()
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "."
	}
	settings := NewCliClientSettings(cwd, GetAgentDir())
	var report string
	choice := ""
	if len(args) > 0 {
		choice = args[0]
	}
	switch choice {
	case "", "status":
		report = settings.TelemetryStatus()
	case "on":
		report, err = settings.SetTelemetryEnabledText(true)
	case "off":
		report, err = settings.SetTelemetryEnabledText(false)
	default:
		return usage()
	}
	if err != nil {
		return fail(err.Error(), nil)
	}
	fmt.Println(report)
	return handled()
}

func runShutdown(args []string) PublicCommandResult {
	options, ok := parseBooleanOptions(args, []string{"--force", "--json"}, "shutdown")
	if !ok {
		return handledFailed()
	}
	return handledWithExit(RunShutdownAll(options["--json"], options["--force"], CurrentStateRoot()))
}

func runPackage(args []string) PublicCommandResult {
	if len(args) == 0 {
		hint := fmt.Sprintf("Run \"%s help package\" for usage.", AppName)
		return fail("Missing package command.", &hint)
	}
	subcommand := args[0]
	if subcommand == "uninstall" {
		hint := "Use \"beehive package remove\"."
		return fail("Unknown package command: uninstall", &hint)
	}
	children := make([]string, 0)
	for _, spec := range GetChildCommandSpecs([]string{"package"}) {
		children = append(children, spec.Path[len(spec.Path)-1])
	}
	if !containsString(children, subcommand) {
		hint := fmt.Sprintf("Run \"%s help package\" for usage.", AppName)
		if suggestion := FindCommandSuggestion(subcommand, children); suggestion != "" {
			hint = fmt.Sprintf("Did you mean \"%s package %s\"?", AppName, suggestion)
		}
		return fail(fmt.Sprintf("Unknown package command: %s", subcommand), &hint)
	}
	rest := args[1:]
	if subcommand == "list" && len(rest) > 0 {
		return fail(fmt.Sprintf("Usage: %s package list", AppName), nil)
	}
	packageArgs := []string{subcommand}
	if subcommand == "update" {
		for _, arg := range rest {
			if arg == "--self" || arg == "--extensions" || arg == "--extension" || arg == "--force" {
				return fail("Package updates accept only an optional source.", nil)
			}
		}
		if len(rest) > 1 {
			return fail(fmt.Sprintf("Usage: %s package update [source]", AppName), nil)
		}
		if len(rest) == 0 {
			packageArgs = append(packageArgs, "--extensions")
		} else {
			packageArgs = append(packageArgs, rest...)
		}
	} else {
		packageArgs = append(packageArgs, rest...)
	}
	result := HandlePackageCommand(packageArgs)
	return PublicCommandResult{Handled: true, ExitCode: result.ExitCode}
}

func splitOperandsAndOptions(args []string) ([]string, []string, bool) {
	for i, arg := range args {
		if strings.HasPrefix(arg, "-") {
			options := args[i:]
			if hasPositionalArguments(options) {
				return nil, nil, false
			}
			return args[:i], options, true
		}
	}
	return args, nil, true
}

func rewriteNestedCommand(parent, subcommand, flag string, args []string) PublicCommandResult {
	if len(args) == 0 || args[0] != subcommand {
		if len(args) == 0 {
			hint := fmt.Sprintf("Run \"%s help %s\" for usage.", AppName, parent)
			return fail("Missing "+parent+" command.", &hint)
		}
		hint := fmt.Sprintf("Run \"%s help %s\" for usage.", AppName, parent)
		if suggestion := FindCommandSuggestion(args[0], []string{subcommand}); suggestion != "" {
			hint = fmt.Sprintf("Did you mean \"%s %s %s\"?", AppName, parent, suggestion)
		}
		return fail(fmt.Sprintf("Unknown %s command: %s", parent, args[0]), &hint)
	}
	usage := fmt.Sprintf("%s %s %s", AppName, parent, subcommand)
	if spec := GetCommandSpec([]string{parent, subcommand}); spec != nil {
		usage = fmt.Sprintf("%s %s", AppName, spec.Usage)
	}
	operands, options, ok := splitOperandsAndOptions(args[1:])
	if !ok {
		return fail("Usage: "+usage, nil)
	}
	validCount := len(operands) <= 1
	if parent != "model" {
		validCount = len(operands) > 0 && len(operands) <= 2
	}
	if !validCount {
		return fail("Usage: "+usage, nil)
	}
	rewritten := []string{InternalRuntimeCommandMarker, flag}
	rewritten = append(rewritten, operands...)
	rewritten = append(rewritten, options...)
	return continueWith(rewritten)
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
		path := ExtractHelpCommandPath(args, 1)
		if IsHelpCommandRequest(path) {
			return printRequestedHelp(path)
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
	separator := -1
	for i, arg := range args {
		if arg == "--" {
			separator = i
			break
		}
	}
	for i, arg := range args {
		if i > 0 && (separator < 0 || i < separator) && (arg == "--help" || arg == "-h") {
			return printRequestedHelp(getCommandPath(args[:i]))
		}
	}
	if err := RequireAgentDir(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		return handledFailed()
	}
	rest := args[1:]
	switch command {
	case "agents":
		return PublicCommandResult{Args: rest, ExplicitAgentsView: true}
	case "list", "sessions":
		return runInternalAgentCommand(command, rest)
	case "attach":
		if len(rest) == 0 || strings.HasPrefix(rest[0], "-") || hasPositionalArguments(rest[1:]) {
			return fail("Usage: beehive attach <agent>", nil)
		}
		if hasConflictingAttachOption(rest[1:]) {
			return fail("attach cannot be combined with --resume, --continue, or --fork.", nil)
		}
		agent := rest[0]
		rewritten := append([]string{"--resume", agent}, rest[1:]...)
		return PublicCommandResult{Args: rewritten, AttachAgent: &agent}
	case "stop":
		max := 1
		if !requireOperandCount(rest, 1, &max, "stop") {
			return handledFailed()
		}
		return runInternalAgentCommand("kill", rest)
	case "rename":
		if !requireOperandCount(rest, 2, nil, "rename") {
			return handledFailed()
		}
		return runInternalAgentCommand("rename", rest)
	case "send":
		return runInternalAgentCommand("send", rest)
	case "schedule":
		return runNestedAgentCommand("schedule", "cron", rest)
	case "status":
		return runStatus(rest)
	case "doctor":
		return runDoctor(rest)
	case "telemetry":
		return runTelemetry(rest)
	case "incident":
		return handledWithExit(RunIncident(rest))
	case "shutdown":
		return runShutdown(rest)
	case "package":
		return runPackage(rest)
	case "mcp":
		return handledWithExit(RunMCPManagementCommand(rest))
	case "model":
		return rewriteNestedCommand("model", "list", "--list-models", rest)
	case "session":
		return rewriteNestedCommand("session", "export", "--export", rest)
	case "prompt":
		return handledWithExit(RunPromptCommand(rest, os.Stdout, os.Stderr))
	case "skills":
		load := func(cwd, agentDir string) ([]SkillStatus, error) {
			resources, err := core.LoadResources(core.NewResourceLoaderOptions(cwd, agentDir))
			if err != nil {
				return nil, err
			}
			rows := make([]SkillStatus, 0, len(resources.SkillStatuses))
			for _, row := range resources.SkillStatuses {
				rows = append(rows, SkillStatus{Name: row.Name, Description: row.SkillState.Describe(), Path: row.Path})
			}
			return rows, nil
		}
		return handledWithExit(RunSkillsCommand(rest, GetAgentDir(), load, os.Stdout, os.Stderr))
	case "web":
		return handledWithExit(RunWebCommand(rest))
	case "factory":
		return handledWithExit(RunFactoryCommand(rest))
	case "config":
		if len(rest) > 0 {
			return fail(fmt.Sprintf("Usage: %s config", AppName), nil)
		}
		return continueWith(args)
	default:
		return continueWith(args)
	}
}
