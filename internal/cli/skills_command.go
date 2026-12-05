package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/core"
)

type SkillsCommandArgs struct {
	Cwd  *string
	Json bool
}

func ParseSkillsCommandArgs(args []string) (SkillsCommandArgs, error) {
	var out SkillsCommandArgs
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			out.Json = true
		case "--cwd":
			if i+1 >= len(args) {
				return out, fmt.Errorf("--cwd requires a value")
			}
			i++
			v := args[i]
			out.Cwd = &v
		default:
			return out, fmt.Errorf("unknown option %q", args[i])
		}
	}
	return out, nil
}

type SkillStatus = core.SkillStatus
type SkillsResourceLoader func(cwd, agentDir string) ([]SkillStatus, error)

func RunSkillsCommand(args []string, agentDir string, load SkillsResourceLoader, stdout, stderr *os.File) int {
	parsed, err := ParseSkillsCommandArgs(args)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\nRun `beehive help skills` for usage.\n", err)
		return 1
	}
	cwd := "."
	if parsed.Cwd != nil {
		cwd = *parsed.Cwd
	} else if wd, e := os.Getwd(); e == nil {
		cwd = wd
	}
	cwd, _ = filepath.Abs(cwd)
	statuses, err := load(cwd, agentDir)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1
	}
	if parsed.Json {
		if statuses == nil {
			statuses = []SkillStatus{}
		}
		b, e := json.Marshal(struct {
			Skills []SkillStatus `json:"skills"`
		}{statuses})
		if e != nil {
			fmt.Fprintf(stderr, "Error: %v\n", e)
			return 1
		}
		fmt.Fprintln(stdout, string(b))
	} else {
		for _, s := range statuses {
			fmt.Fprintf(stdout, "%s  %s\n    %s\n", s.Name, s.Describe(), s.Path)
		}
	}
	return 0
}
