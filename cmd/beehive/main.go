package main

import (
	"os"

	"github.com/csmoke66/beehive/internal/cli"
	"github.com/csmoke66/beehive/internal/daemon"
)

func main() {
	args := os.Args[1:]
	if len(args) == 0 || args[0] != "worker" {
		_ = os.Unsetenv(daemon.WorkerRoleEnv)
	}
	os.Exit(cli.MainWithRuntime(args, cli.PrintRuntime{}))
}
