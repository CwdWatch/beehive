package core

import (
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type LoadSkillsFromDirResult struct {
	Skills      []Skill
	Diagnostics []ResourceDiagnostic
}

func scopeForSkillSource(s string) SourceScope {
	switch s {
	case "user":
		return ScopeUser
	case "project":
		return ScopeProject
	default:
		return ScopeTemporary
	}
}
func pythonImportName(name string) string { return strings.ReplaceAll(name, "-", "_") }
func validPythonImportName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}
func loadSkillFromFile(file, source string) (*Skill, []ResourceDiagnostic) {
	var ds []ResourceDiagnostic
	raw, e := os.ReadFile(file)
	if e != nil {
		return nil, []ResourceDiagnostic{WarningDiagnostic(e.Error(), skillStringPtr(file))}
	}
	if !utf8.Valid(raw) {
		return nil, []ResourceDiagnostic{WarningDiagnostic("stream did not contain valid UTF-8", skillStringPtr(file))}
	}
	fm, _, e := ParseFrontmatter(string(raw))
	if e != nil {
		return nil, []ResourceDiagnostic{WarningDiagnostic("invalid YAML frontmatter: "+e.Error(), skillStringPtr(file))}
	}
	dir := filepath.Dir(file)
	parent := filepath.Base(dir)
	desc, _ := fm["description"].(string)
	for _, msg := range ValidateSkillDescription(desc) {
		ds = append(ds, WarningDiagnostic(msg, skillStringPtr(file)))
	}
	name, _ := fm["name"].(string)
	if name == "" {
		name = parent
	}
	for _, msg := range ValidateSkillName(name, parent) {
		ds = append(ds, WarningDiagnostic(msg, skillStringPtr(file)))
	}
	if strings.TrimSpace(desc) == "" {
		return nil, ds
	}
	var py *SkillPythonMetadata
	if filepath.Base(file) == "SKILL.md" {
		pp := filepath.Join(dir, "pyproject.toml")
		if info, e := os.Stat(pp); e == nil && info.Mode().IsRegular() {
			imp := pythonImportName(name)
			if !validPythonImportName(imp) {
				ds = append(ds, WarningDiagnostic("python skill import name \""+imp+"\" is invalid", skillStringPtr(pp)))
			} else {
				pkg := filepath.Join(dir, "src", imp, "__init__.py")
				if info, e := os.Stat(pkg); e != nil || !info.Mode().IsRegular() {
					ds = append(ds, WarningDiagnostic("python skill package src/"+imp+"/__init__.py not found", skillStringPtr(pp)))
				} else {
					py = &SkillPythonMetadata{ImportName: imp, PackagePath: dir, PyprojectPath: pp}
				}
			}
		}
	}
	scope := scopeForSkillSource(source)
	base := dir
	skill := Skill{Name: name, Description: desc, FilePath: file, BaseDir: dir, SourceInfo: CreateSyntheticSourceInfo(file, source, scope, &base), DisableModelInvocation: fm["disable-model-invocation"] == true, Kind: SkillMarkdown, Python: py}
	if py != nil {
		skill.Kind = SkillPython
	}
	return &skill, ds
}
func LoadSkillFromFile(file, source string) (*Skill, []ResourceDiagnostic) {
	return loadSkillFromFile(file, source)
}
func LoadSkillsFromDir(dir, source string) LoadSkillsFromDirResult {
	result, _ := loadSkillsFromDir(dir, source, true, newIgnoreMatcher(), dir)
	return result
}

func loadSkillsFromDir(dir, source string, includeRootFiles bool, matcher *IgnoreMatcher, root string) (LoadSkillsFromDirResult, *IgnoreMatcher) {
	var result LoadSkillsFromDirResult
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return result, matcher
	}
	matcher.addRules(dir, root)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return result, matcher
	}
	for _, entry := range entries {
		if entry.Name() != "SKILL.md" {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		st, err := os.Stat(path)
		rel := filepath.ToSlash(PathRelative(root, path))
		if err == nil && st.Mode().IsRegular() && !matcher.ignores(rel, false) {
			if skill, diagnostics := loadSkillFromFile(path, source); skill != nil {
				result.Skills = append(result.Skills, *skill)
				result.Diagnostics = append(result.Diagnostics, diagnostics...)
			} else {
				result.Diagnostics = append(result.Diagnostics, diagnostics...)
			}
		}
		return result, matcher
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" {
			continue
		}
		path := filepath.Join(dir, name)
		st, err := os.Stat(path)
		if err != nil {
			continue
		}
		isDir, isFile := st.IsDir(), st.Mode().IsRegular()
		rel := filepath.ToSlash(PathRelative(root, path))
		ignorePath := rel
		if isDir {
			ignorePath += "/"
		}
		if matcher.ignores(ignorePath, isDir) {
			continue
		}
		if isDir {
			sub, _ := loadSkillsFromDir(path, source, false, matcher, root)
			result.Skills = append(result.Skills, sub.Skills...)
			result.Diagnostics = append(result.Diagnostics, sub.Diagnostics...)
			continue
		}
		if !isFile || !includeRootFiles || !SkillMarkdownName(name) {
			continue
		}
		if skill, diagnostics := loadSkillFromFile(path, source); skill != nil {
			result.Skills = append(result.Skills, *skill)
			result.Diagnostics = append(result.Diagnostics, diagnostics...)
		} else {
			result.Diagnostics = append(result.Diagnostics, diagnostics...)
		}
	}
	return result, matcher
}
func skillStringPtr(s string) *string { return &s }
