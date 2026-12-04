package core

import (
	"path/filepath"
	"sort"
)

// ResourceType identifies a session skill or prompt resource.
type ResourceType uint8

const (
	SkillsResource ResourceType = iota
	PromptsResource
)

func resourceTypeDirName(t ResourceType) string {
	if t == SkillsResource {
		return "skills"
	}
	return "prompts"
}

// ResourceOrigin describes whether a resource is package-provided or top-level.
type ResourceOrigin uint8

const (
	PackageOrigin ResourceOrigin = iota
	TopLevelOrigin
)

// MetadataSource identifies the source of a resolved resource.
type MetadataSource struct{ Kind, Package string }

var (
	LocalResourceSource   = MetadataSource{Kind: "local"}
	AutoResourceSource    = MetadataSource{Kind: "auto"}
	BuiltinResourceSource = MetadataSource{Kind: "builtin"}
)

func PackageResourceSource(source string) MetadataSource {
	return MetadataSource{Kind: "package", Package: source}
}
func (s MetadataSource) sourceLabel() string {
	if s.Kind == "package" {
		return s.Package
	}
	return s.Kind
}

// PathMetadata records a resource's provenance and resolution base.
type PathMetadata struct {
	Source  MetadataSource
	Scope   SourceScope
	Origin  ResourceOrigin
	BaseDir string
}

type DisabledBy string

const (
	DisabledBySettings     DisabledBy = "settings"
	DisabledByWebSearchOff DisabledBy = "webSearchOff"
	DisabledByMcpLogin     DisabledBy = "mcpLogin"
)

// ResolvedResource is one path with its disabled reason and provenance.
type ResolvedResource struct {
	Path       string
	DisabledBy *DisabledBy
	Metadata   PathMetadata
}

func (r ResolvedResource) Enabled() bool { return r.DisabledBy == nil }

// ResolvedPaths contains resolved resources and diagnostics.
type ResolvedPaths struct {
	Skills, Prompts []ResolvedResource
	Diagnostics     []ResourceDiagnostic
}

type MissingSourceAction uint8

const (
	InstallMissingSource MissingSourceAction = iota
	SkipMissingSource
	ErrorMissingSource
)

type PackageFilter struct{ Skills, Prompts *[]string }

func (f PackageFilter) get(t ResourceType) *[]string {
	if t == SkillsResource {
		return f.Skills
	}
	return f.Prompts
}

type ConfiguredSource struct {
	Source string
	Scope  SourceScope
	Filter *PackageFilter
}
type BeehiveManifest struct{ Skills, Prompts *[]string }

func (m BeehiveManifest) entries(t ResourceType) *[]string {
	if t == SkillsResource {
		return m.Skills
	}
	return m.Prompts
}

type resourceMapEntry struct {
	path     string
	metadata PathMetadata
	disabled *DisabledBy
}
type ResourceMap struct {
	entries []resourceMapEntry
	index   map[string]struct{}
}

func (m *ResourceMap) Add(path string, metadata PathMetadata, disabled *DisabledBy) {
	if path == "" {
		return
	}
	if m.index == nil {
		m.index = make(map[string]struct{})
	}
	if _, ok := m.index[path]; ok {
		return
	}
	m.index[path] = struct{}{}
	m.entries = append(m.entries, resourceMapEntry{path, metadata, disabled})
}

type ResourceAccumulator struct {
	Skills, Prompts ResourceMap
	Diagnostics     []ResourceDiagnostic
}

func (a *ResourceAccumulator) mapFor(t ResourceType) *ResourceMap {
	if t == SkillsResource {
		return &a.Skills
	}
	return &a.Prompts
}
func resourcePrecedenceRank(m PathMetadata) uint8 {
	if m.Source.Kind == "builtin" {
		return 5
	}
	if m.Origin == PackageOrigin {
		return 4
	}
	rank := uint8(0)
	if m.Scope != ScopeProject {
		rank = 2
	}
	if m.Source.Kind != "local" {
		rank++
	}
	return rank
}
func canonicalResourcePath(path string) string {
	if p, e := filepath.EvalSymlinks(path); e == nil {
		return p
	}
	if p, e := filepath.Abs(path); e == nil {
		return filepath.Clean(p)
	}
	return filepath.Clean(path)
}
func resolvedFromMap(m ResourceMap) []ResolvedResource {
	entries := make([]resourceMapEntry, len(m.entries))
	copy(entries, m.entries)
	sort.SliceStable(entries, func(i, j int) bool {
		return resourcePrecedenceRank(entries[i].metadata) < resourcePrecedenceRank(entries[j].metadata)
	})
	seen := make(map[string]bool)
	out := make([]ResolvedResource, 0, len(entries))
	for _, e := range entries {
		key := canonicalResourcePath(e.path)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, ResolvedResource{Path: e.path, DisabledBy: e.disabled, Metadata: e.metadata})
	}
	return out
}
func ToResolvedPaths(a ResourceAccumulator) ResolvedPaths {
	return ResolvedPaths{Skills: resolvedFromMap(a.Skills), Prompts: resolvedFromMap(a.Prompts), Diagnostics: a.Diagnostics}
}
func settingsResourceArray(s *Settings, t ResourceType) []string {
	if t == SkillsResource {
		if s.skills == nil {
			return nil
		}
		return append([]string(nil), s.skills...)
	}
	if s.prompts == nil {
		return nil
	}
	return append([]string(nil), s.prompts...)
}
func topLevelMetadata(source MetadataSource, scope SourceScope) PathMetadata {
	return PathMetadata{Source: source, Scope: scope, Origin: TopLevelOrigin}
}
