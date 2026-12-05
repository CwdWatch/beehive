package types

import (
	"strings"
	"sync"
	"unicode"
)

const (
	SessionSlashCommandCustomType       = "session_slash_command"
	SessionSlashCommandResultCustomType = "session_slash_command_result"
)

var SessionSlashCommandNames = []string{"compact", "refine", "goal", "autonomous"}

func IsSessionSlashCommandName(v string) bool {
	for _, x := range SessionSlashCommandNames {
		if x == v {
			return true
		}
	}
	return false
}

type SlashCommandExecution uint8

const (
	SlashCommandExecutionClient SlashCommandExecution = iota
	SlashCommandExecutionSession
)

type BuiltinSlashCommand struct {
	Name, Description string
	Execution         SlashCommandExecution
	ArgumentHint      *string
	Aliases           []string
	TakesArgument     bool
}

var BuiltinSlashCommands = []BuiltinSlashCommand{{Name: "settings", Description: "Open settings menu", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "export", Description: "Export session (HTML default, or specify path: .html/.jsonl)", Execution: SlashCommandExecutionClient, ArgumentHint: stringPtr("[path]"), Aliases: []string{}, TakesArgument: true}, {Name: "import", Description: "Import and resume a session from a JSONL file", Execution: SlashCommandExecutionClient, ArgumentHint: stringPtr("<path.jsonl>"), Aliases: []string{}, TakesArgument: true}, {Name: "share", Description: "Share session as a secret GitHub gist", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "copy", Description: "Copy last agent message to clipboard", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "btw", Description: "Ask a side question without adding it to the session; replies follow up, esc returns", Execution: SlashCommandExecutionClient, ArgumentHint: stringPtr("<question>"), Aliases: []string{"side"}, TakesArgument: true}, {Name: "name", Description: "Set or show the session display name", Execution: SlashCommandExecutionClient, ArgumentHint: stringPtr("[name]"), Aliases: []string{"rename"}, TakesArgument: true}, {Name: "session", Description: "Show session info", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "cost", Description: "Show or reset this session tree's displayed cost", Execution: SlashCommandExecutionClient, ArgumentHint: stringPtr("[reset]"), Aliases: []string{}, TakesArgument: true}, {Name: "system-prompt", Description: "Show the exact system prompt sent to the model", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "logs", Description: "Show where daemon and client logs are saved", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "context", Description: "Show token, cost, and context usage for agent and sub-agents", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{"usage"}, TakesArgument: false}, {Name: "changelog", Description: "Show changelog entries", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "hotkeys", Description: "Show all keyboard shortcuts", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "fork", Description: "Create a new fork from a previous user message", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "clone", Description: "Duplicate the current session at the current position", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "tree", Description: "Navigate session tree (switch branches)", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "login", Description: "Configure provider authentication", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "logout", Description: "Remove provider authentication", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "mcp", Description: "Open the MCP connections menu (Tab filters by typed text)", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "plugins", Description: "Browse and connect external services", Execution: SlashCommandExecutionClient, ArgumentHint: stringPtr("[search]"), Aliases: []string{}, TakesArgument: true}, {Name: "new", Description: "Start a new session, optionally named and/or with an initial prompt", Execution: SlashCommandExecutionClient, ArgumentHint: stringPtr("[--name \"session name\" --] [prompt]"), Aliases: []string{"clear"}, TakesArgument: true}, {Name: "edit_context", Description: "Edit the model-visible context as JSON in $EDITOR", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "compact", Description: "Compact the session context; optional instructions focus the summary", Execution: SlashCommandExecutionSession, ArgumentHint: stringPtr("[instructions]"), Aliases: []string{}, TakesArgument: false}, {Name: "refine", Description: "Refine continual harness prompt notes, skills, subagents, and memory", Execution: SlashCommandExecutionSession, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "harness", Description: "Browse and delete local and global harness entries", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "run", Description: "Run a named workflow with JSON input and output", Execution: SlashCommandExecutionClient, ArgumentHint: stringPtr("[workflow [JSON]]"), Aliases: []string{}, TakesArgument: true}, {Name: "goal", Description: "Set or view a persistent goal; supports pause, resume, and clear", Execution: SlashCommandExecutionSession, ArgumentHint: stringPtr("[objective]"), Aliases: []string{}, TakesArgument: true}, {Name: "heartbeat", Description: "Set or view a persistent heartbeat; delivery defaults to steer, use --follow-up to queue; supports pause, resume, stop, and clear", Execution: SlashCommandExecutionClient, ArgumentHint: stringPtr("[status|pause|resume|stop|[every <duration>] [--steer|--follow-up] <instruction>]"), Aliases: []string{}, TakesArgument: true}, {Name: "heartbeats", Description: "View and manage all user and agent heartbeats", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "resume", Description: "Open the agents view, or resume a session by id or path", Execution: SlashCommandExecutionClient, ArgumentHint: stringPtr("[id|path]"), Aliases: []string{}, TakesArgument: true}, {Name: "reload", Description: "Reload keybindings, skills, and prompts", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}, {Name: "quit", Description: "Quit Beehive", Execution: SlashCommandExecutionClient, ArgumentHint: nil, Aliases: []string{}, TakesArgument: false}}

func stringPtr(s string) *string { return &s }

type ResolvedSlashCommand struct {
	Name         string
	OriginalName string
	IsAlias      bool
	Args         string
}

func ParseSlashCommand(text string) (string, string, bool) {
	if !strings.HasPrefix(text, "/") {
		return "", "", false
	}
	r := text[1:]
	i := strings.IndexFunc(r, unicode.IsSpace)
	if i < 0 {
		return r, "", true
	}
	return r[:i], strings.TrimSpace(r[i:]), true
}
func MovedToSettings(n string) bool {
	switch n {
	case "model", "effort", "thinking", "subagent-settings", "fast", "tier", "factory", "telemetry", "rlm-max-depth", "speed", "autonomous":
		return true
	}
	return false
}
func SlashCommandEditDistance(a, b string) int {
	ar, br := []rune(a), []rune(b)
	prev := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i, x := range ar {
		cur := make([]int, len(br)+1)
		cur[0] = i + 1
		for j, y := range br {
			cost := 0
			if x != y {
				cost = 1
			}
			cur[j+1] = min(prev[j+1]+1, cur[j]+1, prev[j]+cost)
		}
		prev = cur
	}
	return prev[len(br)]
}
func FindSlashCommandSuggestion(input string, candidates []string) *string {
	if len(candidates) == 0 {
		return nil
	}
	best := candidates[0]
	dist := SlashCommandEditDistance(input, best)
	for _, s := range candidates[1:] {
		d := SlashCommandEditDistance(input, s)
		if d < dist {
			best, dist = s, d
		}
	}
	threshold := max(2, len(input)/3)
	if len(input) <= 3 {
		threshold = 1
	}
	if dist <= threshold {
		return &best
	}
	return nil
}

// SlashCommandRegistry resolves builtin names and aliases from the shared command table.
type SlashCommandRegistry struct {
	commands    []BuiltinSlashCommand
	byName      map[string]int
	aliasToName map[string]string
}

func BuiltinSlashCommandRegistry() *SlashCommandRegistry {
	registry := &SlashCommandRegistry{commands: make([]BuiltinSlashCommand, len(BuiltinSlashCommands)), byName: make(map[string]int), aliasToName: make(map[string]string)}
	for i, command := range BuiltinSlashCommands {
		command.Aliases = append([]string(nil), command.Aliases...)
		registry.commands[i] = command
		registry.byName[command.Name] = i
		for _, alias := range command.Aliases {
			registry.aliasToName[alias] = command.Name
		}
	}
	return registry
}

var builtinSlashRegistryOnce sync.Once
var builtinSlashRegistry *SlashCommandRegistry

// BuiltinSlashCommandRegistryCached returns the shared read-only registry.
func BuiltinSlashCommandRegistryCached() *SlashCommandRegistry {
	builtinSlashRegistryOnce.Do(func() { builtinSlashRegistry = BuiltinSlashCommandRegistry() })
	return builtinSlashRegistry
}

func (r *SlashCommandRegistry) All() []BuiltinSlashCommand {
	commands := make([]BuiltinSlashCommand, len(r.commands))
	copy(commands, r.commands)
	for i := range commands {
		commands[i].Aliases = append([]string(nil), commands[i].Aliases...)
	}
	return commands
}
func (r *SlashCommandRegistry) ResolveName(name string) (string, bool) {
	if canonical, ok := r.aliasToName[name]; ok {
		return canonical, true
	}
	_, ok := r.byName[name]
	return name, ok
}
func (r *SlashCommandRegistry) IsBuiltin(name string) bool { _, ok := r.ResolveName(name); return ok }
func (r *SlashCommandRegistry) Get(name string) (BuiltinSlashCommand, bool) {
	canonical, ok := r.ResolveName(name)
	if !ok {
		return BuiltinSlashCommand{}, false
	}
	command := r.commands[r.byName[canonical]]
	command.Aliases = append([]string(nil), command.Aliases...)
	return command, true
}
func (r *SlashCommandRegistry) TakesArgument(name string) bool {
	if name == "clear" {
		return false
	}
	command, ok := r.Get(name)
	return ok && command.TakesArgument
}
func (r *SlashCommandRegistry) Parse(text string) (ResolvedSlashCommand, bool) {
	name, args, ok := ParseSlashCommand(text)
	if !ok {
		return ResolvedSlashCommand{}, false
	}
	canonical, ok := r.ResolveName(name)
	if !ok {
		return ResolvedSlashCommand{}, false
	}
	return ResolvedSlashCommand{Name: canonical, OriginalName: name, IsAlias: canonical != name, Args: args}, true
}
func (r *SlashCommandRegistry) SuggestionCandidates() []string {
	var candidates []string
	for _, command := range r.commands {
		candidates = append(candidates, command.Name)
		candidates = append(candidates, command.Aliases...)
	}
	return candidates
}
