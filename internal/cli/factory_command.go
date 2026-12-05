package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
)

type factoryListing struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
}

func RunFactoryCommand(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Missing factory command.")
		fmt.Fprintln(os.Stderr, `Run "beehive help factory" for usage.`)
		return 1
	}
	op := args[0]
	if op != "list" && op != "import" && op != "export" {
		message := fmt.Sprintf("Error: Unknown factory command: %s", op)
		if suggestion := FindCommandSuggestion(op, []string{"list", "import", "export"}); suggestion != "" {
			message += fmt.Sprintf(" (did you mean \"%s\"?)", suggestion)
		}
		fmt.Fprintln(os.Stderr, message)
		fmt.Fprintln(os.Stderr, "Run `beehive help factory` for usage.")
		return 1
	}
	jsonMode := false
	operands := []string{}
	var outPath string
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json":
			jsonMode = true
		case a == "--out":
			if i+1 == len(args) {
				return factoryUsage("--out requires a file path")
			}
			i++
			outPath = args[i]
		case strings.HasPrefix(a, "-"):
			return factoryUsage(fmt.Sprintf("unknown option %q", a))
		default:
			operands = append(operands, a)
		}
	}
	payload := map[string]any{"op": op}
	switch op {
	case "list":
		if len(operands) != 0 {
			return factoryUsage("Usage: beehive factory list [--json]")
		}
	case "import":
		if len(operands) != 1 {
			return factoryUsage("Usage: beehive factory import <path> [--json]")
		}
		path := ExpandTildePath(operands[0])
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			fmt.Fprintf(os.Stderr, "Error: machine file not found: %s\n", path)
			return 1
		}
		payload["path"] = path
	case "export":
		if len(operands) != 1 || outPath == "" {
			return factoryUsage("Usage: beehive factory export <name> --out <path> [--json]")
		}
		payload["name"] = operands[0]
		payload["out"] = ExpandTildePath(outPath)
	}
	input, _ := json.Marshal(payload)
	script := `import json,sys
from rlm.factory import cli_dispatch
print(json.dumps(cli_dispatch(json.loads(sys.stdin.read() or "{}"))))`
	python, err := core.EnsureKernelPython(core.EnsureKernelPythonOptions{})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: kernel python unavailable: %v\n", err)
		return 1
	}
	cmd := exec.Command(python, "-P", "-s", "-c", script)
	cmd.Stdin = strings.NewReader(string(input))
	cmd.Env = make([]string, 0)
	for k, v := range core.PythonProcessEnvironment() {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			lines := strings.Split(strings.TrimSpace(string(exitErr.Stderr)), "\n")
			if len(lines) > 3 {
				lines = lines[len(lines)-3:]
			}
			fmt.Fprintf(os.Stderr, "Error: the kernel python failed (exit %d): %s\n", exitErr.ExitCode(), strings.Join(lines, " | "))
		} else {
			fmt.Fprintf(os.Stderr, "Error: failed to run the kernel python: %v\n", err)
		}
		return 1
	}
	var result map[string]any
	if err := json.Unmarshal(out, &result); err != nil {
		fmt.Fprintf(os.Stderr, "Error: unreadable kernel result: %v\n", err)
		return 1
	}
	if op == "list" {
		return renderFactoryList(result, jsonMode)
	}
	return renderFactoryResult(result, jsonMode, map[string]string{"import": "imported", "export": "exported"}[op])
}

func factoryUsage(message string) int {
	fmt.Fprintln(os.Stderr, "Error:", message)
	fmt.Fprintln(os.Stderr, "Run `beehive help factory` for usage.")
	return 1
}
func dispatchFailed(v map[string]any) bool {
	ok, _ := v["ok"].(bool)
	if ok {
		return false
	}
	if errors, ok := v["errors"].([]any); ok {
		for _, e := range errors {
			if s, ok := e.(string); ok {
				fmt.Fprintln(os.Stderr, "Error:", s)
			}
		}
	}
	return true
}
func printFactoryJSON(v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err == nil {
		fmt.Println(string(b))
	}
}
func renderFactoryList(v map[string]any, jsonMode bool) int {
	if dispatchFailed(v) {
		return 1
	}
	if jsonMode {
		printFactoryJSON(v)
		return 0
	}
	if warnings, ok := v["warnings"].([]any); ok {
		for _, w := range warnings {
			if s, ok := w.(string); ok {
				fmt.Fprintln(os.Stderr, "Warning:", s)
			}
		}
	}
	machines := []factoryListing{}
	b, _ := json.Marshal(v["machines"])
	_ = json.Unmarshal(b, &machines)
	if len(machines) == 0 {
		fmt.Println("No machines in the library.")
		return 0
	}
	width := 0
	for _, m := range machines {
		if n := len([]rune(m.Name)); n > width {
			width = n
		}
	}
	for _, m := range machines {
		fmt.Printf("%-*s  %s  %s\n", width, m.Name, m.Source, m.Description)
	}
	return 0
}
func renderFactoryResult(v map[string]any, jsonMode bool, verb string) int {
	if dispatchFailed(v) {
		return 1
	}
	if jsonMode {
		printFactoryJSON(v)
		return 0
	}
	name, _ := v["name"].(string)
	path, _ := v["path"].(string)
	source, hasSource := v["source"].(string)
	if verb == "exported" {
		if hasSource {
			fmt.Printf("Exported %s to %s (from %s).\n", name, path, source)
		} else {
			fmt.Printf("Exported %s to %s.\n", name, path)
		}
	} else {
		fmt.Printf("Imported %s into %s.\n", name, path)
	}
	return 0
}
