package core

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

type SegmentKind string

const (
	Static          SegmentKind = "static"
	Dynamic         SegmentKind = "dynamic"
	RefineSkillName             = "refine"
)

type PromptSegment struct {
	Name   string
	Kind   SegmentKind
	Source string
	Text   string
	Parts  []AssetSegment
}

func (s PromptSegment) NamedParts() [][3]string {
	out := [][3]string{}
	for _, p := range s.Parts {
		out = append(out, [3]string{p.Name, p.Body, p.After})
	}
	if len(out) == 0 {
		out = append(out, [3]string{s.Name, s.Text, ""})
	}
	return out
}

type ModelPromptPart struct{ Name, Body string }
type GlobalSystemPrompt struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

type BuildSystemPromptOptions struct {
	GlobalSystemPrompts                []GlobalSystemPrompt
	CustomPrompt                       *string
	ModelPromptExtras                  *string
	ModelPromptParts                   []ModelPromptPart
	VisionCapable                      *bool
	SelectedTools                      []string
	AppendSystemPrompt                 *string
	Cwd                                string
	MessagesPath                       *string
	ContextFiles                       [][2]string
	Skills                             []Skill
	AllowRecursion                     *bool
	RlmDepth                           *uint32
	RlmParentAgent                     *string
	FactoryChild, Daemonless, CanSpawn bool
	GenericMCPServers                  []string
}
type SystemPromptBreakdown struct {
	Segments        []PromptSegment
	Assembled       string
	CachedPrefixLen int
}

func BuildSystemPrompt(o BuildSystemPromptOptions) string {
	return SystemPromptBreakdownFor(o).Assembled
}
func SystemPromptBreakdownFor(o BuildSystemPromptOptions) SystemPromptBreakdown {
	s := []PromptSegment{}
	add := func(n, src string, k SegmentKind, text string, parts []AssetSegment) {
		s = append(s, PromptSegment{n, k, src, text, parts})
	}
	if o.CustomPrompt != nil && *o.CustomPrompt != "" {
		add("custom", "--system-prompt", Static, *o.CustomPrompt, nil)
	} else {
		for _, x := range []struct {
			n string
			p []AssetSegment
		}{{"core", promptCore}, {"usage", promptUsage}, {"opinionated", promptOpinionated}} {
			add(x.n, LayerSource(x.n), Static, promptText(x.p), x.p)
		}
		if len(o.ModelPromptParts) > 0 {
			ps := []AssetSegment{}
			for i, p := range o.ModelPromptParts {
				a := "\n\n"
				if i == len(o.ModelPromptParts)-1 {
					a = ""
				}
				ps = append(ps, AssetSegment{p.Name, p.Body, a})
			}
			add("model-prompts", LayerSource("model-prompts"), Static, promptText(ps), ps)
		} else if o.ModelPromptExtras != nil {
			add("model-prompts", LayerSource("model-prompts"), Static, *o.ModelPromptExtras, nil)
		}
	}
	prefix := 0
	for _, x := range s {
		prefix += len(x.Text)
	}
	if len(s) > 1 {
		prefix += 2 * (len(s) - 1)
	}
	tools := o.SelectedTools
	if tools == nil {
		tools = []string{"python_repl"}
	}
	haspy, hasbash := false, false
	for _, t := range tools {
		if t == "python_repl" {
			haspy = true
		}
		if t == "bash" {
			hasbash = true
		}
	}
	add("packages", "kernel bootstrap defaults", Dynamic, "Pre-installed Python packages: requests, httpx, yaml (PyYAML), tomli, dotenv (python-dotenv), pandas, numpy, scipy, bs4 (Beautiful Soup), lxml, pydantic, tyro.\nInstall additional packages with `uv pip install <pkg>` (this is a uv-managed venv with no pip module).", nil)
	if len(o.ContextFiles) > 0 {
		ls := []string{"# Project Context", "", "Project-specific instructions and guidelines:", ""}
		for _, f := range o.ContextFiles {
			ls = append(ls, fmt.Sprintf("## %s\n\n%s", f[0], f[1]))
		}
		add("project-context", "AGENTS.md discovery", Dynamic, strings.Join(ls, "\n"), nil)
	}
	if inventory := strings.TrimSpace(FormatSkillsForPrompt(o.Skills)); (haspy || hasbash) && inventory != "" {
		add("skills-inventory", "skill discovery", Dynamic, inventory, nil)
	}
	if haspy && len(o.GenericMCPServers) > 0 {
		seen := map[string]bool{}
		names := []string{}
		for _, n := range o.GenericMCPServers {
			if !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
		sort.Strings(names)
		ls := []string{"# Generic MCP Connections", "", "Generic MCP connections are accessed through the pre-imported Python `mcp` object in the Python REPL, not as top-level native tool namespaces or installed Python skills.", "Enabled generic MCP servers: `" + strings.Join(names, "`, `") + "`."}
		for _, n := range names {
			ls = append(ls, fmt.Sprintf("For `%s`, first discover its tools with `await mcp.list_tools(\"%s\")`, then call one with `await mcp.call_tool(\"%s\", \"<tool>\", arguments).", n, n, n))
		}
		add("mcp-servers", "generic MCP settings", Dynamic, strings.Join(ls, "\n"), nil)
	}
	mp := "not persisted"
	if o.MessagesPath != nil {
		mp = *o.MessagesPath
	}
	lines := []string{"Current date: " + time.Now().UTC().Format("2006-01-02"), "Working directory: " + strings.ReplaceAll(o.Cwd, "\\", "/"), "Conversation log: " + strings.ReplaceAll(mp, "\\", "/")}
	if o.VisionCapable != nil {
		if *o.VisionCapable {
			lines = append(lines, "Image input: this model can see images; `attach_image` loads them into context.")
		} else {
			lines = append(lines, "Image input: this model cannot see images; `attach_image` errors for it.")
		}
	}
	add("environment", "session configuration", Dynamic, strings.Join(lines, "\n"), nil)
	depth := uint32(0)
	if o.RlmDepth != nil {
		depth = *o.RlmDepth
	}
	role := fmt.Sprintf("Recursive agent depth: %d (%s)", depth, map[bool]string{true: "root", false: "not root"}[depth == 0])
	if o.Daemonless {
		if o.CanSpawn {
			role += "\nThis session has no daemon: heartbeats never fire, and background `bash()` completions wake you with a queued `[bash-done]` turn; the run waits for live background commands and your subagents before it exits. Subagent replies and exit notices still wake you."
		} else {
			role += "\nThis session has no daemon: `rlm.spawn` is unavailable, heartbeats never fire, and background `bash()` completions wake you with a queued `[bash-done]` turn."
		}
	}
	if haspy {
		role += "\n`await bash(cmd)` waits at most 1 second. If the command is still running, it returns a snapshot: `r.running` is True, `r.exit_code` is None, `r.output` is the output so far, and `r.handle` is the live handle. A completed result has `r.running` False and an integer `r.exit_code`. The command keeps running after a snapshot; end the turn and collect the final result on the `[bash-done]` notification.\nDo not run long blocking work in a cell; start long Python work as an asyncio task. A task still running when its cell ends wakes you with a `[task-done]` notification when it finishes. To wait for background work, end your turn; never wait by sleeping or polling."
	} else {
		role += "\nThis session has no Python REPL (`python_repl` tool): the programmatic tools described above are unavailable here."
	}
	if o.AllowRecursion != nil && !*o.AllowRecursion {
		role += "\nSubagent spawning is disabled in this session."
	}
	if depth > 0 {
		parent := "your parent agent"
		if o.RlmParentAgent != nil {
			parent = *o.RlmParentAgent
		}
		role += fmt.Sprintf("\nYou are a child agent spawned by %s. Task prompts are labeled `[task from parent]`.", parent)
		if o.FactoryChild {
			role += "\nYour final message is this state's output, which the factory reads; do not message the parent."
		} else if haspy {
			role += "\nWhen you end a turn because an assigned task is complete, first send the result to your parent with `await agent_message.send(message, receiver_role=\"parent\")`; your final assistant text alone is not a report."
		}
		if haspy {
			role += "\nFor long-running work, report brief progress with `await rlm.progress_note('...')` (at most 512 characters, throttled to about one note per 10 seconds); the parent sees notes without needing a reply."
		}
	}
	if role != "" {
		add("session-role", "RLM recursion state", Dynamic, role, nil)
	}
	for _, prompt := range o.GlobalSystemPrompts {
		if prompt.ID != "" && strings.TrimSpace(prompt.Content) != "" {
			add("global:"+prompt.ID, "settings.json", Dynamic, prompt.Content, nil)
		}
	}
	if o.AppendSystemPrompt != nil && *o.AppendSystemPrompt != "" {
		add("appended-prompt", "--append-system-prompt", Dynamic, *o.AppendSystemPrompt, nil)
	}
	texts := []string{}
	for _, x := range s {
		texts = append(texts, x.Text)
	}
	return SystemPromptBreakdown{s, strings.Join(texts, "\n\n"), prefix}
}
