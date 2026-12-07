package core

import (
	"os"
	"path/filepath"
	"strings"
)

// SourceInfoIndex retains the first provenance entry for each resolved path.
type SourceInfoIndex []struct {
	Key  string
	Info SourceInfo
}

// ResourceResolutionOptions controls session-facing resource path selection.
type ResourceResolutionOptions struct {
	Cwd                   string
	NoSkills              bool
	NoPromptTemplates     bool
	AdditionalSkillPaths  []string
	AdditionalPromptPaths []string
}

type ResolutionOutput struct {
	Resolved    ResolvedPaths
	SkillPaths  []string
	PromptPaths []string
	SourceInfos SourceInfoIndex
}

func metadataSourceInfo(m PathMetadata, path string) SourceInfo {
	var base *string
	if m.BaseDir != "" {
		v := m.BaseDir
		base = &v
	}
	origin := OriginTopLevel
	if m.Origin == PackageOrigin {
		origin = OriginPackage
	}
	return SourceInfo{Path: path, Source: m.Source.sourceLabel(), Scope: m.Scope, Origin: origin, BaseDir: base}
}

// IndexSourceInfos records provenance for every resource path, first entry wins.
func IndexSourceInfos(index *SourceInfoIndex, resources []ResolvedResource) {
	for _, r := range resources {
		key := r.Path
		found := false
		for _, e := range *index {
			if e.Key == key {
				found = true
				break
			}
		}
		if !found {
			*index = append(*index, struct {
				Key  string
				Info SourceInfo
			}{key, metadataSourceInfo(r.Metadata, key)})
		}
	}
}

// FindSourceInfo finds exact provenance or the nearest resource directory owner.
func FindSourceInfo(index SourceInfoIndex, filePath string) *SourceInfo {
	normalized := filePath
	for _, e := range index {
		if e.Key == normalized {
			out := e.Info
			out.Path = normalized
			return &out
		}
	}
	for _, e := range index {
		if strings.HasPrefix(normalized, strings.TrimRight(e.Key, "/")+"/") {
			out := e.Info
			out.Path = normalized
			return &out
		}
	}
	return nil
}

func mapSkillResource(r ResolvedResource) string {
	if r.Metadata.Source.Kind != "auto" && r.Metadata.Origin != PackageOrigin {
		return r.Path
	}
	st, err := os.Stat(r.Path)
	if err != nil || !st.IsDir() {
		return r.Path
	}
	candidate := filepath.Join(r.Path, "SKILL.md")
	if _, err = os.Stat(candidate); err == nil {
		return candidate
	}
	return r.Path
}

func enabledResourcePaths(resources []ResolvedResource) []string {
	out := make([]string, 0, len(resources))
	for _, r := range resources {
		if r.Enabled() {
			out = append(out, r.Path)
		}
	}
	return out
}

// MergeResourcePaths resolves relative/tilde paths and de-duplicates canonical paths in order.
func MergeResourcePaths(primary, additional []string, cwd string) []string {
	out := make([]string, 0, len(primary)+len(additional))
	seen := map[string]bool{}
	for _, entry := range append(append([]string{}, primary...), additional...) {
		resolved := resolveSessionResourcePath(entry, cwd)
		key := canonicalResourcePath(resolved)
		if !seen[key] {
			seen[key] = true
			out = append(out, resolved)
		}
	}
	return out
}

func resolveSessionResourcePath(input, cwd string) string {
	input = strings.TrimSpace(input)
	home, _ := os.UserHomeDir()
	join := func(base, path string) string {
		if filepath.IsAbs(path) || base == "" {
			return path
		}
		return strings.TrimRight(base, string(filepath.Separator)) + string(filepath.Separator) + path
	}
	if home == "" {
		home = "."
	}
	if input == "~" {
		return home
	}
	if strings.HasPrefix(input, "~/") {
		return join(home, input[2:])
	}
	if strings.HasPrefix(input, "~") {
		return join(home, input[1:])
	}
	return join(cwd, input)
}

// ResolveSessionResources builds session paths and provenance from package resolution output.
func ResolveSessionResources(resolved ResolvedPaths, options ResourceResolutionOptions) ResolutionOutput {
	var infos SourceInfoIndex
	IndexSourceInfos(&infos, resolved.Skills)
	IndexSourceInfos(&infos, resolved.Prompts)
	promptPaths := enabledResourcePaths(resolved.Prompts)
	if options.NoPromptTemplates {
		promptPaths = nil
	}
	promptPaths = MergeResourcePaths(promptPaths, options.AdditionalPromptPaths, options.Cwd)
	var skillPaths []string
	if !options.NoSkills {
		for _, r := range resolved.Skills {
			if r.Enabled() && r.Metadata.Source.Kind == "builtin" {
				skillPaths = append(skillPaths, mapSkillResource(r))
			}
		}
	}
	skillPaths = append(skillPaths, options.AdditionalSkillPaths...)
	if !options.NoSkills {
		for _, r := range resolved.Skills {
			if r.Enabled() && r.Metadata.Source.Kind != "builtin" {
				skillPaths = append(skillPaths, mapSkillResource(r))
			}
		}
	}
	skillPaths = MergeResourcePaths(skillPaths, nil, options.Cwd)
	return ResolutionOutput{Resolved: resolved, SkillPaths: skillPaths, PromptPaths: promptPaths, SourceInfos: infos}
}
