// Package cli implements the Beehive command line entry point.
package cli

// Main runs the CLI with the built-in print runtime.
func Main(args []string) int { return MainWithRuntime(args, PrintRuntime{}) }
