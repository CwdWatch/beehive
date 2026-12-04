// Package cli implements the Beehive command line entry point.
package cli

import (
	"context"
	"fmt"
	webapp "github.com/csmoke66/beehive/internal/web"
	"net"
	"os"
	"strings"
)

// Main dispatches the command line. The full command surface is filled by the
// command-specific implementation; no-argument interactive mode opens the web UI.
func Main(args []string) int {
	if len(args) >= 2 && args[0] == "--mode" && args[1] == "daemon" {
		return RunDaemonMode(args[2:])
	}
	if len(args) > 0 {
		switch args[0] {
		case "--version", "version":
			fmt.Println(PackagedVersion())
			return 0
		case "--help":
			usage()
			return 0
		case "help":
			if len(args) > 1 {
				text := FormatCommandHelp(args[1:])
				if text != "" {
					fmt.Println(text)
					return 0
				}
			}
			usage()
			return 0
		case "web":
			return runWeb(args[1:])
		case "config":
			return RunConfig()
		case "models", "model":
			search := ""
			if len(args) > 1 {
				search = args[len(args)-1]
			}
			return RunListModels(search)
		case "list", "sessions", "stop", "rename", "send", "schedule":
			command := args[0]
			if command == "stop" {
				command = "kill"
			}
			if command == "schedule" {
				command = "cron"
			}
			return RunDaemonCommandCLI(command, args[1:])
		case "mcp":
			return RunMCPManagementCommand(args[1:])
		case "factory":
			return RunFactoryCommand(args[1:])
		case "incident":
			return RunIncident(args[1:])
		case "shutdown":
			return RunShutdown(args[1:])
		}
	}
	commands := map[string]bool{}
	for _, name := range PublicCommandNames() {
		commands[name] = true
	}
	removed := map[string]bool{}
	for _, name := range RemovedCommandNames {
		removed[name] = true
	}
	args = RotateGlobalFlagsBeforeCommand(args, commands, removed)
	if len(args) > 0 && commands[args[0]] {
		switch args[0] {
		case "help":
			if len(args) > 1 {
				if h := FormatCommandHelp(args[1:]); h != "" {
					fmt.Println(h)
					return 0
				}
			}
			usage()
			return 0
		case "config":
			return RunConfig()
		case "models", "model":
			search := ""
			if len(args) > 1 {
				search = args[len(args)-1]
			}
			return RunListModels(search)
		case "list", "sessions", "stop", "rename", "send", "schedule":
			command := args[0]
			if command == "stop" {
				command = "kill"
			}
			if command == "schedule" {
				command = "cron"
			}
			return RunDaemonCommandCLI(command, args[1:])
		case "mcp":
			return RunMCPManagementCommand(args[1:])
		case "factory":
			return RunFactoryCommand(args[1:])
		case "incident":
			return RunIncident(args[1:])
		case "shutdown":
			return RunShutdown(args[1:])
		}
	}
	parsed := ParseArgs(args)
	for _, d := range parsed.Diagnostics {
		if d.IsError {
			fmt.Fprintln(os.Stderr, "Error:", d.Message)
			return 2
		}
		fmt.Fprintln(os.Stderr, "Warning:", d.Message)
	}
	if parsed.Version {
		fmt.Println(PackagedVersion())
		return 0
	}
	if parsed.Help {
		usage()
		return 0
	}
	if parsed.Mode != nil && *parsed.Mode == ModeDaemon {
		code, err := RunDaemonMode(parsed.DaemonSocket)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			return 1
		}
		return code
	}
	if parsed.Export != nil {
		out := ""
		if len(parsed.Messages) > 0 {
			out = parsed.Messages[0]
		}
		if e := ExportSession(*parsed.Export, out); e != nil {
			fmt.Fprintln(os.Stderr, e)
			return 1
		}
		return 0
	}
	if parsed.ListModels != nil {
		search := ""
		if *parsed.ListModels != nil {
			search = **parsed.ListModels
		}
		return RunListModels(search)
	}
	if parsed.Mode != nil && *parsed.Mode == ModeInteractive || parsed.Mode == nil && !parsed.Print {
		return RunInteractiveMode()
	}
	fmt.Fprintln(os.Stderr, "print mode requires the agent runtime, which is unavailable in this CLI build")
	return 1
}
func usage() { fmt.Print(FormatTopLevelHelp()) }
func runWeb(args []string) int {
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	addr := fs.String("host", "127.0.0.1", "listen host")
	port := fs.Int("port", 7878, "listen port")
	open := fs.Bool("open", false, "open browser")
	if e := fs.Parse(args); e != nil {
		return 2
	}
	socket := DefaultDaemonSocketPath()
	cwd, _ := os.Getwd()
	if e := EnsureDaemonRunning(context.Background(), socket, cwd); e != nil {
		fmt.Fprintln(os.Stderr, "Error:", e)
		return 1
	}
	listener, e := net.Listen("tcp", fmt.Sprintf("%s:%d", *addr, *port))
	if e != nil {
		listener, e = net.Listen("tcp", fmt.Sprintf("%s:0", *addr))
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			return 1
		}
	}
	url := fmt.Sprintf("http://%s/", listener.Addr().String())
	fmt.Println(url)
	if *open {
		openBrowser(url)
	}
	opts := webapp.WebOptions{SocketPath: socket, AgentDir: GetAgentDir(), Cwd: cwd}
	if e = webapp.Serve(listener, opts, nil); e != nil {
		fmt.Fprintln(os.Stderr, e)
		return 1
	}
	return 0
}
func splitCommand(s string) []string { return strings.Fields(s) }

func stdinIsTerminal() bool {
	info, err := os.Stdin.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
