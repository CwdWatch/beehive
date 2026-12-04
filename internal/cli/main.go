// Package cli implements the Beehive command line entry point.
package cli

import (
	"flag"
	"fmt"
	"os"
	"strings"
)

// Main dispatches the command line. The full command surface is filled by the
// command-specific implementation; no-argument interactive mode opens the web UI.
func Main(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "--version", "version":
			fmt.Println("beehive")
			return 0
		case "--help", "help":
			usage()
			return 0
		case "web":
			return runWeb(args[1:])
		case "shutdown", "daemon", "config", "models", "sessions", "mcp", "factory", "incident":
			fmt.Fprintf(os.Stderr, "%s: command unavailable\n", args[0])
			return 1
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
	addr := fs.String("addr", "", "web address")
	_ = fs.Parse(args)
	_ = addr
	fmt.Fprintln(os.Stderr, "web server is not available")
	return 1
}
func splitCommand(s string) []string { return strings.Fields(s) }
