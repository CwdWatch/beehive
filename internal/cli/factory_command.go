package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func RunFactoryCommand(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: beehive factory <list|import|export>")
		return 2
	}
	op := args[0]
	payload := map[string]any{"op": op}
	pos := []string{}
	jsonMode := false
	for i := 1; i < len(args); i++ {
		if args[i] == "--json" {
			jsonMode = true
			continue
		}
		if args[i] == "--out" && i+1 < len(args) {
			i++
			payload["out"] = args[i]
			continue
		}
		pos = append(pos, args[i])
	}
	switch op {
	case "list":
	case "import":
		if len(pos) < 1 {
			fmt.Fprintln(os.Stderr, "factory import requires a path")
			return 2
		}
		payload["path"] = pos[0]
	case "export":
		if len(pos) < 1 || payload["out"] == nil {
			fmt.Fprintln(os.Stderr, "factory export requires a name and --out path")
			return 2
		}
		payload["name"] = pos[0]
	default:
		fmt.Fprintln(os.Stderr, "Unknown factory command:", op)
		return 2
	}
	input, _ := json.Marshal(payload)
	script := `import json,sys
from rlm.factory import cli_dispatch
print(json.dumps(cli_dispatch(json.loads(sys.stdin.read() or "{}"))))`
	cmd := exec.Command("python3", "-c", script)
	cmd.Stdin = strings.NewReader(string(input))
	cmd.Stderr = os.Stderr
	out, e := cmd.Output()
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		return 1
	}
	var value any
	if json.Unmarshal(out, &value) != nil {
		fmt.Print(string(out))
		return 0
	}
	if jsonMode {
		b, _ := json.MarshalIndent(value, "", "  ")
		fmt.Println(string(b))
	} else {
		fmt.Println(value)
	}
	return 0
}
