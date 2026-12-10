package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/csmoke66/beehive/internal/db"
)

func runDBCommand(args []string) int {
	if len(args) != 1 || args[0] != "import" {
		fmt.Fprintln(os.Stderr, "Usage: beehive db import")
		return 1
	}
	home := GetAgentDir()
	if home == "" {
		fmt.Fprintln(os.Stderr, "Error: HOME or BEEHIVE_CODING_AGENT_DIR is required")
		return 1
	}
	for _, daemon := range DiscoverDaemons(CurrentStateRoot()) {
		if daemon.Status != DaemonOrphanFile {
			fmt.Fprintf(os.Stderr, "Error: stop the daemon before importing (%s)\n", daemon.SocketPath)
			return 1
		}
	}
	database, err := db.OpenHome(home)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: open database: %v\n", err)
		return 1
	}
	areas, err := database.ImportLegacyAreas(context.Background(), home)
	for _, area := range areas {
		fmt.Printf("%s: complete\n", area)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	return 0
}
