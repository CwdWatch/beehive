package core

import (
	"os"
	"path/filepath"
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
		if err == nil {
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
	if data, err := os.ReadFile(input); err == nil {
		value := string(data)
		return &value
	}
	value := input
	return &value
}
