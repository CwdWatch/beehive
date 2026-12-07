package main

import (
	"os"

	"github.com/csmoke66/beehive/internal/cli"
	"github.com/csmoke66/beehive/internal/daemon"
)

func main() {
	args := os.Args[1:]
	prepareLaunchEnvironment(args)
	os.Exit(cli.MainWithRuntime(args, cli.PrintRuntime{}))
}

func prepareLaunchEnvironment(args []string) {
	if len(args) == 0 || args[0] != "worker" {
		daemon.StripInheritedWorkerEnv()
	}
}
