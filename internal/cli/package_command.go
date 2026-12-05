package cli

import (
	"fmt"
	"os"

	"github.com/csmoke66/beehive/internal/core"
)

type PackageCommandOutcome struct{ ExitCode *int }
type packageCommand uint8

const (
	packageInstall packageCommand = iota
	packageRemove
	packageUpdate
	packageList
)

func (c packageCommand) usage() string {
	switch c {
	case packageInstall:
		return fmt.Sprintf("%s package install <source> [--local]", AppName)
	case packageRemove:
		return fmt.Sprintf("%s package remove <source> [--local]", AppName)
	case packageUpdate:
		return fmt.Sprintf("%s package update [source]", AppName)
	case packageList:
		return fmt.Sprintf("%s package list", AppName)
	}
	return ""
}

type packageOptions struct {
	local, help                                                                    bool
	invalidOption, invalidArgument, missingOptionValue, conflictingOptions, source *string
}

func ptrValue(value string) *string { return &value }
func parsePackageCommand(args []string) (packageCommand, packageOptions, bool) {
	if len(args) == 0 {
		return 0, packageOptions{}, false
	}
	var command packageCommand
	switch args[0] {
	case "uninstall", "remove":
		command = packageRemove
	case "install":
		command = packageInstall
	case "update":
		command = packageUpdate
	case "list":
		command = packageList
	default:
		return 0, packageOptions{}, false
	}
	o := packageOptions{}
	var extensionSource *string
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			o.help = true
		case arg == "--local" && (command == packageInstall || command == packageRemove):
			o.local = true
		case arg == "--extensions" && command == packageUpdate:
		case arg == "--extension" && command == packageUpdate:
			if i+1 < len(args) && args[i+1] != "" && args[i+1][0] != '-' {
				i++
				if extensionSource != nil {
					if o.conflictingOptions == nil {
						o.conflictingOptions = ptrValue("--extension can only be provided once")
					}
				} else {
					extensionSource = ptrValue(args[i])
				}
			} else if o.missingOptionValue == nil {
				o.missingOptionValue = ptrValue(arg)
			}
		case len(arg) > 0 && arg[0] == '-':
			if o.invalidOption == nil {
				o.invalidOption = ptrValue(arg)
			}
		default:
			if o.source == nil {
				o.source = ptrValue(arg)
			} else if o.invalidArgument == nil {
				o.invalidArgument = ptrValue(arg)
			}
		}
	}
	if extensionSource != nil {
		if o.source != nil && o.conflictingOptions == nil {
			o.conflictingOptions = ptrValue("--extension cannot be combined with a positional source")
		}
		o.source = extensionSource
	}
	return command, o, true
}
func printPackageCommandHelp(command packageCommand) {
	usage := command.usage()
	switch command {
	case packageInstall:
		fmt.Printf("Usage:\n  %s\n\nInstall a package and add it to user settings.\n\nOptions:\n  --local    Unsupported: repository settings cannot activate packages\n\nExamples:\n  %s package install npm:@foo/bar\n  %s package install git:github.com/user/repo\n  %s package install git:git@github.com:user/repo\n  %s package install https://github.com/user/repo\n  %s package install ssh://git@github.com/user/repo\n  %s package install ./local/path\n", usage, AppName, AppName, AppName, AppName, AppName, AppName)
	case packageRemove:
		fmt.Printf("Usage:\n  %s\n\nRemove a package and its source from settings.\n\nOptions:\n  --local    Remove from project settings (%s/settings.json)\n\nExamples:\n  %s package remove npm:@foo/bar\n", usage, ConfigDirName, AppName)
	case packageUpdate:
		fmt.Printf("Usage:\n  %s\n\nUpdate installed packages, or one package when a source is given.\n\nOptions:\n  --extension <source>    Update one package only\n", usage)
	case packageList:
		fmt.Printf("Usage:\n  %s\n\nList active packages from user settings.\n", usage)
	}
}
func packageFail(message string, hint *string) PackageCommandOutcome {
	fmt.Fprintln(os.Stderr, message)
	if hint != nil {
		fmt.Fprintln(os.Stderr, *hint)
	}
	exit := 1
	return PackageCommandOutcome{ExitCode: &exit}
}
func packageHint(command packageCommand) *string { return ptrValue("Usage: " + command.usage()) }
func HandlePackageCommand(args []string) PackageCommandOutcome {
	command, o, ok := parsePackageCommand(args)
	if !ok {
		return PackageCommandOutcome{}
	}
	if o.help {
		printPackageCommandHelp(command)
		return PackageCommandOutcome{}
	}
	commandName := []string{"install", "remove", "update", "list"}[command]
	if o.invalidOption != nil {
		if *o.invalidOption == "-l" && (command == packageInstall || command == packageRemove) {
			return packageFail("Option -l was removed. Use \"--local\".", nil)
		}
		return packageFail(fmt.Sprintf("Unknown option %s for %q.", *o.invalidOption, commandName), ptrValue(fmt.Sprintf("Use \"%s --help\" or \"%s\".", AppName, command.usage())))
	}
	if o.missingOptionValue != nil {
		return packageFail("Missing value for "+*o.missingOptionValue+".", packageHint(command))
	}
	if o.invalidArgument != nil {
		return packageFail("Unexpected argument "+*o.invalidArgument+".", packageHint(command))
	}
	if o.conflictingOptions != nil {
		return packageFail(*o.conflictingOptions, packageHint(command))
	}
	if (command == packageInstall || command == packageRemove) && o.source == nil {
		return packageFail("Missing "+commandName+" source.", packageHint(command))
	}
	if command == packageInstall && o.local {
		return packageFail("Project packages are not activated from repository settings. Install without --local to use your user settings.", nil)
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "."
	}
	agentDir := GetAgentDir()
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(cwd, agentDir))
	ReportPackageSettingsErrors(settings, "package command")
	manager := core.NewPackageManager(cwd, agentDir, settings)
	manager.SetProgressCallback(func(event core.ProgressEvent) {
		if event.Kind == core.ProgressStart && event.Message != nil {
			fmt.Println(*event.Message)
		}
	})
	scope := core.User
	if o.local {
		scope = core.Project
	}
	switch command {
	case packageInstall:
		source := *o.source
		if err := manager.InstallAndPersist(source, scope); err != nil {
			return packageFail("Error: "+err.Error(), nil)
		}
		fmt.Println("Installed " + source)
	case packageRemove:
		source := *o.source
		removed, err := manager.RemoveAndPersist(source, scope)
		if err != nil {
			return packageFail("Error: "+err.Error(), nil)
		}
		if !removed {
			fmt.Fprintf(os.Stderr, "No matching package found for %s\n", source)
			exit := 1
			return PackageCommandOutcome{ExitCode: &exit}
		}
		fmt.Println("Removed " + source)
	case packageList:
		PrintPackageList(manager.ListConfiguredPackages())
	case packageUpdate:
		source := ""
		if o.source != nil {
			source = *o.source
		}
		if err := manager.UpdatePackages(source); err != nil {
			return packageFail("Error: "+err.Error(), nil)
		}
		if o.source != nil {
			fmt.Println("Updated " + source)
		} else {
			fmt.Println("Updated packages")
		}
	}
	return PackageCommandOutcome{}
}
func PrintPackageList(packages []core.ConfiguredPackage) {
	if len(packages) == 0 {
		fmt.Println("No packages installed.")
		return
	}
	var users, projects []core.ConfiguredPackage
	for _, pkg := range packages {
		switch pkg.Scope {
		case core.User:
			users = append(users, pkg)
		case core.Project:
			projects = append(projects, pkg)
		}
	}
	if len(users) > 0 {
		fmt.Println("User packages:")
		for _, pkg := range users {
			printConfiguredPackage(pkg)
		}
	}
	if len(projects) > 0 {
		if len(users) > 0 {
			fmt.Println()
		}
		fmt.Println("Project packages:")
		for _, pkg := range projects {
			printConfiguredPackage(pkg)
		}
	}
}
func printConfiguredPackage(pkg core.ConfiguredPackage) {
	source := pkg.Source
	if pkg.Filtered {
		source += " (filtered)"
	}
	fmt.Println("  " + source)
	if pkg.InstalledPath != nil {
		fmt.Println("    " + *pkg.InstalledPath)
	}
}
func ReportPackageSettingsErrors(settings *core.SettingsManager, context string) {
	for _, err := range settings.DrainErrors() {
		scope := "global"
		if err.Scope == core.SettingsScopeProject {
			scope = "project"
		}
		fmt.Fprintf(os.Stderr, "Warning (%s, %s settings): %s\n", context, scope, err.Message)
	}
}
