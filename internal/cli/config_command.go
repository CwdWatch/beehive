package cli

import (
	"fmt"
	"os"
	"path/filepath"
)

// RunConfig reports the resources configuration locations without invoking a terminal UI.
func RunConfig() int {
	root := GetAgentDir()
	if root == "" {
		fmt.Fprintln(os.Stderr, "Error: HOME or BEEHIVE_CODING_AGENT_DIR is required for agent settings")
		return 1
	}
	for _, p := range []string{"settings.json", "skills", "prompts", "packages.json"} {
		name := filepath.Join(root, p)
		_, err := os.Stat(name)
		state := "missing"
		if err == nil {
			state = "present"
		}
		fmt.Printf("%s: %s\n", p, state)
	}
	return 0
}
