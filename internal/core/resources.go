package core

import (
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

var contextFileCandidates = [...]string{"AGENTS.md", "AGENTS.MD", "CLAUDE.md", "CLAUDE.MD"}

type ContextFile struct {
	Path    string
	Content string
}

func loadContextFileFromDir(dir string) *ContextFile {
	for _, name := range contextFileCandidates {
		path := filepath.Join(dir, name)
		content, err := os.ReadFile(path)
		if err == nil && utf8.Valid(content) {
			return &ContextFile{Path: path, Content: string(content)}
		}
	}
	return nil
}

// LoadProjectContextFiles returns the global context file followed by cwd ancestors, root first.
func LoadProjectContextFiles(cwd, agentDir string) []ContextFile {
	out := make([]ContextFile, 0)
	seen := make(map[string]struct{})
	if f := loadContextFileFromDir(agentDir); f != nil {
		seen[f.Path] = struct{}{}
		out = append(out, *f)
	}
	ancestors := make([]ContextFile, 0)
	current := cwd
	for {
		if f := loadContextFileFromDir(current); f != nil {
			if _, ok := seen[f.Path]; !ok {
				seen[f.Path] = struct{}{}
				ancestors = append(ancestors, *f)
			}
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	for i := len(ancestors) - 1; i >= 0; i-- {
		out = append(out, ancestors[i])
	}
	return out
}

func DiscoverSystemPromptFile(cwd, agentDir string) string {
	project := filepath.Join(cwd, ConfigDirName, "SYSTEM.md")
	if _, err := os.Stat(project); err == nil {
		return project
	}
	global := filepath.Join(agentDir, "SYSTEM.md")
	if _, err := os.Stat(global); err == nil {
		return global
	}
	return ""
}
func DiscoverAppendSystemPromptFile(cwd, agentDir string) string {
	project := filepath.Join(cwd, ConfigDirName, "APPEND_SYSTEM.md")
	if _, err := os.Stat(project); err == nil {
		return project
	}
	global := filepath.Join(agentDir, "APPEND_SYSTEM.md")
	if _, err := os.Stat(global); err == nil {
		return global
	}
	return ""
}
func resolvePromptInput(input string) *string {
	if _, err := os.Stat(input); err == nil {
		data, err := os.ReadFile(input)
		if err != nil || !utf8.Valid(data) {
			return nil
		}
		value := string(data)
		return &value
	}
	value := input
	return &value
}

// LoadedResources contains the skills, prompt templates, context files, and system prompt sources for one session.
type LoadedResources struct {
	GlobalSystemPrompts []GlobalSystemPrompt
	Skills              []Skill
	SkillDiagnostics    []ResourceDiagnostic
	SkillStatuses       []SkillStatus
	Prompts             []PromptTemplate
	AgentsFiles         []ContextFile
	SystemPrompt        *string
	AppendSystemPrompt  []string
}

// ResourceLoaderOptions controls resource resolution and session loading.
type ResourceLoaderOptions struct {
	CWD                        string
	AgentDir                   string
	Settings                   *SettingsManager
	BundledSkillsDir           BundledSkillsDir
	ExtraBuiltinSkillOverrides []string
	AdditionalSkillPaths       []string
	AdditionalPromptPaths      []string
	NoSkills                   bool
	NoPromptTemplates          bool
	NoContextFiles             bool
	SystemPrompt               *string
	AppendSystemPrompt         []string
}

func NewResourceLoaderOptions(cwd, agentDir string) ResourceLoaderOptions {
	return ResourceLoaderOptions{CWD: cwd, AgentDir: agentDir, ExtraBuiltinSkillOverrides: []string{}, AdditionalSkillPaths: []string{}, AdditionalPromptPaths: []string{}, AppendSystemPrompt: []string{}}
}

// LoadResources resolves packages and loads the resulting session resources.
func LoadResources(options ResourceLoaderOptions) (*LoadedResources, error) {
	settings := options.Settings
	if settings == nil {
		settings = CreateSettingsManager(options.CWD, options.AgentDir)
	}
	manager := NewPackageManagerWithOptions(PackageManagerOptions{CWD: options.CWD, AgentDir: options.AgentDir, Settings: settings, BundledSkillsDir: options.BundledSkillsDir, ExtraBuiltinSkillOverrides: options.ExtraBuiltinSkillOverrides})
	resolved, err := manager.Resolve()
	if err != nil {
		return nil, err
	}
	resolution := ResolveSessionResources(resolved, ResourceResolutionOptions{Cwd: options.CWD, NoSkills: options.NoSkills, NoPromptTemplates: options.NoPromptTemplates, AdditionalSkillPaths: options.AdditionalSkillPaths, AdditionalPromptPaths: options.AdditionalPromptPaths})
	resources := &LoadedResources{Skills: []Skill{}, SkillDiagnostics: []ResourceDiagnostic{}, SkillStatuses: []SkillStatus{}, Prompts: []PromptTemplate{}, AgentsFiles: []ContextFile{}, AppendSystemPrompt: []string{}}
	resources.GlobalSystemPrompts = settings.GlobalSettings().globalSystemPrompts
	var skillResult LoadSkillsResult
	if !options.NoSkills || len(resolution.SkillPaths) != 0 {
		skillResult = LoadSkills(LoadSkillsOptions{Cwd: options.CWD, AgentDir: options.AgentDir, SkillPaths: resolution.SkillPaths})
	}
	resources.Skills = skillResult.Skills
	demoted := make([]string, 0)
	for i := range resources.Skills {
		skill := &resources.Skills[i]
		if info := FindSourceInfo(resolution.SourceInfos, skill.FilePath); info != nil {
			skill.SourceInfo = *info
		}
		if skill.SourceInfo.Scope == ScopeProject && skill.IsPython() {
			skill.Kind = SkillMarkdown
			skill.Python = nil
			demoted = append(demoted, skill.FilePath)
		}
	}
	resources.SkillDiagnostics = append(resources.SkillDiagnostics, skillResult.Diagnostics...)
	resources.SkillDiagnostics = append(resources.SkillDiagnostics, resolution.Resolved.Diagnostics...)
	for _, path := range options.AdditionalSkillPaths {
		if isLocalResourcePath(path) && !pathExists(path) && !hasDiagnosticPath(resources.SkillDiagnostics, path) {
			resources.SkillDiagnostics = append(resources.SkillDiagnostics, ErrorDiagnostic("Skill path does not exist", new(path)))
		}
	}
	resources.SkillStatuses = buildSkillStatuses(resources.Skills, demoted, resources.SkillDiagnostics, resolution.Resolved.Skills, filepath.Join(options.AgentDir, "settings.json"))
	var prompts []PromptTemplate
	if !options.NoPromptTemplates || len(resolution.PromptPaths) != 0 {
		prompts = LoadPromptTemplates(LoadPromptTemplatesOptions{Cwd: options.CWD, AgentDir: options.AgentDir, PromptPaths: resolution.PromptPaths})
	}
	seenPrompts := make(map[string]bool)
	for _, prompt := range prompts {
		if seenPrompts[prompt.Name] {
			continue
		}
		seenPrompts[prompt.Name] = true
		if info := FindSourceInfo(resolution.SourceInfos, prompt.FilePath); info != nil {
			prompt.SourceInfo = *info
		}
		resources.Prompts = append(resources.Prompts, prompt)
	}
	for _, path := range options.AdditionalPromptPaths {
		if isLocalResourcePath(path) && !pathExists(path) {
			resources.SkillDiagnostics = append(resources.SkillDiagnostics, ErrorDiagnostic("Prompt template path does not exist", new(path)))
		}
	}
	if !options.NoContextFiles {
		resources.AgentsFiles = LoadProjectContextFiles(options.CWD, options.AgentDir)
	}
	systemSource := options.SystemPrompt
	if systemSource == nil {
		if path := DiscoverSystemPromptFile(options.CWD, options.AgentDir); path != "" {
			systemSource = new(path)
		}
	}
	if systemSource != nil {
		resources.SystemPrompt = resolvePromptInput(*systemSource)
	}
	appendSources := options.AppendSystemPrompt
	if len(appendSources) == 0 {
		if path := DiscoverAppendSystemPromptFile(options.CWD, options.AgentDir); path != "" {
			appendSources = []string{path}
		}
	}
	for _, source := range appendSources {
		if text := resolvePromptInput(source); text != nil {
			resources.AppendSystemPrompt = append(resources.AppendSystemPrompt, *text)
		}
	}
	return resources, nil
}

func pathExists(path string) bool { _, err := os.Stat(path); return err == nil }
func isLocalResourcePath(path string) bool {
	trimmed := strings.TrimSpace(path)
	for _, prefix := range []string{"npm:", "git:", "http://", "https://"} {
		if strings.HasPrefix(trimmed, prefix) {
			return false
		}
	}
	return true
}
func hasDiagnosticPath(diagnostics []ResourceDiagnostic, path string) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.Path != nil && *diagnostic.Path == path {
			return true
		}
	}
	return false
}
