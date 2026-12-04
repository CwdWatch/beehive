// Package cli implements the Beehive command line entry point.
package cli

import (
	"context"
	"flag"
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
	fs := flag.NewFlagSet("beehive", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var prompt, mode string
	fs.StringVar(&prompt, "mode", "", "execution mode")
	fs.StringVar(&prompt, "prompt", "", "prompt")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_ = mode
	if fs.NArg() > 0 || prompt != "" {
		fmt.Fprintln(os.Stderr, "print mode is not yet available")
		return 1
	}
	return RunInteractiveMode()
}
func usage() {
	fmt.Println("Usage: beehive [flags] [command]\nCommands: web, shutdown, config, models, sessions, mcp")
}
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
