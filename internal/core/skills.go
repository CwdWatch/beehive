package core

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/types"
)

const MaxNameLength = 64
const MaxDescriptionLength = 1024

type SourceScope string

const (
	ScopeUser      SourceScope = "user"
	ScopeProject   SourceScope = "project"
	ScopeTemporary SourceScope = "temporary"
)

type SourceOrigin string

const (
	OriginPackage  SourceOrigin = "package"
	OriginTopLevel SourceOrigin = "topLevel"
)

type SourceInfo struct {
	Path    string       `json:"path"`
	Source  string       `json:"source"`
	Scope   SourceScope  `json:"scope"`
	Origin  SourceOrigin `json:"origin"`
	BaseDir *string      `json:"baseDir,omitempty"`
}
type SkillKind string

const (
	SkillMarkdown SkillKind = "markdown"
	SkillPython   SkillKind = "python"
)

type SkillPythonMetadata struct {
	ImportName    string `json:"importName"`
	PackagePath   string `json:"packagePath"`
	PyprojectPath string `json:"pyprojectPath"`
}
type Skill struct {
	Name                   string               `json:"name"`
	Description            string               `json:"description"`
	FilePath               string               `json:"filePath"`
	BaseDir                string               `json:"baseDir"`
	SourceInfo             SourceInfo           `json:"sourceInfo"`
	DisableModelInvocation bool                 `json:"disableModelInvocation"`
	Kind                   SkillKind            `json:"kind"`
	Python                 *SkillPythonMetadata `json:"python,omitempty"`
}

// PythonSkillRuntimeInfo describes a Python skill that should be prepared in the kernel.
type PythonSkillRuntimeInfo struct {
	Name          string `json:"name"`
	ImportName    string `json:"importName"`
	PackagePath   string `json:"packagePath"`
	PyprojectPath string `json:"pyprojectPath"`
}

func GetPythonSkillRuntimeInfo(skills []Skill) []PythonSkillRuntimeInfo {
	var result []PythonSkillRuntimeInfo
	for _, skill := range skills {
		if !skill.IsPython() || skill.SourceInfo.Scope == ScopeProject {
			continue
		}
		if skill.Python == nil {
			panic("python skill has metadata")
		}
		result = append(result, PythonSkillRuntimeInfo{Name: skill.Name, ImportName: skill.Python.ImportName, PackagePath: skill.Python.PackagePath, PyprojectPath: skill.Python.PyprojectPath})
	}
	return result
}

func (s Skill) IsPython() bool    { return s.Kind == SkillPython }
func (s Skill) KindLabel() string { return string(s.Kind) }
func SkillMarkdownName(name string) bool {
	return filepath.Base(name) != ".md" && filepath.Ext(name) == ".md"
}
func CreateSyntheticSourceInfo(path, source string, scope SourceScope, baseDir *string) SourceInfo {
	return SourceInfo{Path: path, Source: source, Scope: scope, Origin: OriginTopLevel, BaseDir: baseDir}
}
func ValidateSkillName(name, parent string) []string {
	var e []string
	if name != parent {
		e = append(e, fmt.Sprintf("name \"%s\" does not match parent directory \"%s\"", name, parent))
	}
	if len(name) > MaxNameLength {
		e = append(e, fmt.Sprintf("name exceeds %d characters (%d)", MaxNameLength, len(name)))
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			e = append(e, "name contains invalid characters (must be lowercase a-z, 0-9, hyphens only)")
			break
		}
	}
	if name == "" {
		e = append(e, "name contains invalid characters (must be lowercase a-z, 0-9, hyphens only)")
	}
	if strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-") {
		e = append(e, "name must not start or end with a hyphen")
	}
	if strings.Contains(name, "--") {
		e = append(e, "name must not contain consecutive hyphens")
	}
	return e
}
func ValidateSkillDescription(s string) []string {
	if strings.TrimSpace(s) == "" {
		return []string{"description is required"}
	}
	if len(s) > MaxDescriptionLength {
		return []string{fmt.Sprintf("description exceeds %d characters (%d)", MaxDescriptionLength, len(s))}
	}
	return nil
}
func FormatSkillsForPrompt(skills []Skill) string {
	v := make([]Skill, 0, len(skills))
	for _, s := range skills {
		if !s.DisableModelInvocation {
			v = append(v, s)
		}
	}
	if len(v) == 0 {
		return ""
	}
	sort.Slice(v, func(i, j int) bool {
		if v[i].Name != v[j].Name {
			return v[i].Name < v[j].Name
		}
		return v[i].FilePath < v[j].FilePath
	})
	lines := []string{"", "", "The following skills provide specialized instructions for specific tasks.", "Use python_repl to inspect a skill's file when the task matches its description.", "Skills with a python_import are prepared in the persistent Python kernel when available and can be called directly by that import name.", "When a skill file references a relative path, resolve it against the skill directory (parent of SKILL.md / dirname of the path) and use that absolute path in tool commands.", "", "<available_skills>"}
	for _, s := range v {
		lines = append(lines, "  <skill>", "    <name>"+escapeXML(s.Name)+"</name>", "    <type>"+s.KindLabel()+"</type>")
		if s.Python != nil {
			lines = append(lines, "    <python_import>"+escapeXML(s.Python.ImportName)+"</python_import>")
		}
		lines = append(lines, "    <description>"+escapeXML(s.Description)+"</description>", "    <location>"+escapeXML(s.FilePath)+"</location>", "  </skill>")
	}
	lines = append(lines, "</available_skills>")
	return strings.Join(lines, "\n")
}
func escapeXML(value string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&apos;").Replace(value)
}

func skillBlock(s Skill) (string, bool) {
	b, err := os.ReadFile(s.FilePath)
	if err != nil || !utf8.Valid(b) {
		return "", false
	}
	body := strings.TrimSpace(StripFrontmatter(string(b)))
	return fmt.Sprintf("<skill name=\"%s\" location=\"%s\">\nReferences are relative to %s.\n\n%s\n</skill>", s.Name, s.FilePath, s.BaseDir, body), true
}

// ExpandSkillCommand expands known /skill:name commands and in-message references.
func ExpandSkillCommand(text string, skills []Skill) (string, []Skill) {
	if types.ParseSkillBlock(text) != nil {
		return text, []Skill{}
	}
	find := func(name string) *Skill {
		for i := range skills {
			if skills[i].Name == name {
				return &skills[i]
			}
		}
		return nil
	}
	var leading *Skill
	args := ""
	if name, rest, ok := ParseSlashCommand(text); ok && strings.HasPrefix(name, "skill:") {
		leading = find(strings.TrimPrefix(name, "skill:"))
		args = rest
	}
	used := make([]*Skill, 0)
	if leading != nil {
		used = append(used, leading)
	}
	for _, name := range types.SkillReferences(text) {
		if skill := find(name); skill != nil {
			found := false
			for _, prior := range used {
				if prior.Name == skill.Name {
					found = true
					break
				}
			}
			if !found {
				used = append(used, skill)
			}
		}
	}
	blocks := make([]string, 0, len(used))
	readable := make([]Skill, 0, len(used))
	for _, skill := range used {
		if block, ok := skillBlock(*skill); ok {
			blocks = append(blocks, block)
			readable = append(readable, *skill)
		}
	}
	leadingUsed := leading != nil && len(readable) != 0 && readable[0].Name == leading.Name
	message := text
	if leadingUsed {
		message = args
	}
	if len(blocks) == 0 {
		return text, readable
	}
	if message != "" {
		blocks = append(blocks, message)
	}
	return strings.Join(blocks, "\n\n"), readable
}
