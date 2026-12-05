package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/core"
)

type PromptCommandArgs struct {
	Model, Cwd *string
	Json       bool
}

func ParsePromptCommandArgs(args []string) (PromptCommandArgs, error) {
	var p PromptCommandArgs
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			p.Json = true
		case "--model", "--cwd":
			key := args[i]
			if i+1 >= len(args) {
				return p, fmt.Errorf("%s requires a value", key)
			}
			i++
			v := args[i]
			if key == "--model" {
				p.Model = &v
			} else {
				p.Cwd = &v
			}
		case "--help", "-h":
			return p, fmt.Errorf("help requested")
		default:
			return p, fmt.Errorf("unknown option %q", args[i])
		}
	}
	return p, nil
}
func RunPromptCommand(args []string, stdout, stderr *os.File) int {
	p, err := ParsePromptCommandArgs(args)
	if err != nil {
		if err.Error() == "help requested" {
			return 0
		}
		fmt.Fprintf(stderr, "Error: %v\nRun `beehive help prompt` for usage.\n", err)
		return 1
	}
	cwd := "."
	if p.Cwd != nil {
		cwd = *p.Cwd
	} else if wd, e := os.Getwd(); e == nil {
		cwd = wd
	}
	cwd, _ = filepath.Abs(cwd)
	b, errs, err := AssemblePromptBreakdown(cwd, p.Model, GetAgentDir())
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1
	}
	for _, e := range errs {
		fmt.Fprintf(stderr, "Error: %s\n", e)
	}
	if p.Json {
		data, _ := json.Marshal(struct {
			Segments        []any  `json:"segments"`
			CachedPrefixLen int    `json:"cachedPrefixLen"`
			Prompt          string `json:"prompt"`
		}{promptJSONSegments(b), b.CachedPrefixLen, b.Assembled})
		fmt.Fprintln(stdout, string(data))
	} else {
		printPromptText(stdout, b)
	}
	return 0
}
func promptJSONSegments(b core.SystemPromptBreakdown) []any {
	out := []any{}
	for _, s := range b.Segments {
		parts := []any{}
		for _, p := range s.NamedParts() {
			parts = append(parts, map[string]any{"name": p[0], "body": p[1], "after": p[2]})
		}
		out = append(out, map[string]any{"name": s.Name, "kind": string(s.Kind), "source": s.Source, "chars": utf8.RuneCountInString(s.Text), "parts": parts})
	}
	return out
}
func printPromptText(w *os.File, b core.SystemPromptBreakdown) {
	fmt.Fprintln(w, "# beehive system prompt breakdown\n\ncached prefix (static layers, byte-stable across sessions):")
	for _, s := range b.Segments {
		if s.Kind == core.Static {
			fmt.Fprintf(w, "  %-20s %-38s %7d chars\n", s.Name, s.Source, utf8.RuneCountInString(s.Text))
		}
	}
	fmt.Fprintln(w, "dynamic tail (session-specific, appended after the cached prefix):")
	for _, s := range b.Segments {
		if s.Kind == core.Dynamic {
			fmt.Fprintf(w, "  %-20s %-38s %7d chars\n", s.Name, s.Source, utf8.RuneCountInString(s.Text))
		}
	}
	fmt.Fprintf(w, "\ncached prefix: %d of %d total chars; dynamic tail follows\n\n%s\n", b.CachedPrefixLen, utf8.RuneCountInString(b.Assembled), b.Assembled)
}
func AssemblePromptBreakdown(cwd string, model *string, agentDir string) (core.SystemPromptBreakdown, []string, error) {
	prompts := core.LoadModelPrompts(model, agentDir)
	settings := core.CreateSettingsManager(cwd, agentDir)
	disabled, generic, _ := core.MCPManagerPromptGating(nil, agentDir)
	_ = disabled
	r, err := core.LoadResources(core.NewResourceLoaderOptions(cwd, agentDir))
	if err != nil {
		return core.SystemPromptBreakdown{}, nil, err
	}
	contexts := [][2]string{}
	for _, f := range r.AgentsFiles {
		contexts = append(contexts, [2]string{f.Path, f.Content})
	}
	skills := []core.PromptSkill{}
	for _, s := range r.Skills {
		skills = append(skills, core.PromptSkill{Name: s.Name, Description: s.Description, Disabled: s.DisableModelInvocation})
	}
	_ = settings
	depth := uint32(0)
	allow := true
	b := core.SystemPromptBreakdownFor(core.BuildSystemPromptOptions{Cwd: cwd, ContextFiles: contexts, Skills: skills, SelectedTools: []string{"python_repl"}, AllowRecursion: &allow, RlmDepth: &depth, GenericMCPServers: generic, ModelPromptExtras: prompts.Extras, ModelPromptParts: prompts.Parts})
	return b, prompts.Errors, nil
}
