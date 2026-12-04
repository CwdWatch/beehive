package core

import (
	"fmt"
	"path/filepath"
	"sort"
)

type ResourceItem struct {
	Path         string
	Enabled      bool
	Metadata     PathMetadata
	ResourceType ResourceType
	DisplayName  string
	GroupKey     string
	SubgroupKey  string
}
type ResourceSubgroup struct {
	ResourceType ResourceType
	Label        string
	Items        []ResourceItem
}
type ResourceGroup struct {
	Key, Label string
	Scope      SourceScope
	Origin     ResourceOrigin
	Source     MetadataSource
	Subgroups  []ResourceSubgroup
}

func resourceTypeLabel(t ResourceType) string {
	if t == SkillsResource {
		return "Skills"
	}
	return "Prompts"
}
func groupLabel(m PathMetadata) string {
	if m.Origin == PackageOrigin {
		word := "user"
		if m.Scope == ProjectScope {
			word = "project"
		}
		return m.Source.sourceLabel() + " (" + word + ")"
	}
	switch m.Source.Kind {
	case "builtin":
		return "Built-in"
	case "auto":
		if m.Scope == ProjectScope {
			return "Project (.beehive)"
		}
		return "User (~/.beehive/)"
	default:
		if m.Scope == ProjectScope {
			return "Project settings"
		}
		return "User settings"
	}
}
func resourceDisplayName(path string, t ResourceType) string {
	base := filepath.Base(path)
	if t == SkillsResource && base == "SKILL.md" {
		return filepath.Base(filepath.Dir(path))
	}
	return base
}
func originDebugName(origin ResourceOrigin) string {
	if origin == PackageOrigin {
		return "Package"
	}
	return "TopLevel"
}
func scopeDebugName(scope SourceScope) string {
	if scope == ProjectScope {
		return "Project"
	}
	return "User"
}

// buildResourceGroups reproduces config-selector ordering and display labels.
func BuildResourceGroups(resolved ResolvedPaths) []ResourceGroup {
	var groups []ResourceGroup
	add := func(resource ResolvedResource, kind ResourceType) {
		metadata := resource.Metadata
		key := fmt.Sprintf("%s:%s:%s", originDebugName(metadata.Origin), scopeDebugName(metadata.Scope), metadata.Source.sourceLabel())
		groupIndex := -1
		for i := range groups {
			if groups[i].Key == key {
				groupIndex = i
				break
			}
		}
		if groupIndex < 0 {
			groups = append(groups, ResourceGroup{Key: key, Label: groupLabel(metadata), Scope: metadata.Scope, Origin: metadata.Origin, Source: metadata.Source})
			groupIndex = len(groups) - 1
		}
		group := &groups[groupIndex]
		subgroupIndex := -1
		for i := range group.Subgroups {
			if group.Subgroups[i].ResourceType == kind {
				subgroupIndex = i
				break
			}
		}
		if subgroupIndex < 0 {
			group.Subgroups = append(group.Subgroups, ResourceSubgroup{ResourceType: kind, Label: resourceTypeLabel(kind)})
			subgroupIndex = len(group.Subgroups) - 1
		}
		group.Subgroups[subgroupIndex].Items = append(group.Subgroups[subgroupIndex].Items, ResourceItem{
			Path: resource.Path, Enabled: resource.Enabled(), Metadata: metadata, ResourceType: kind,
			DisplayName: resourceDisplayName(resource.Path, kind), GroupKey: key,
			SubgroupKey: key + ":" + resourceTypeLabel(kind),
		})
	}
	for _, resource := range resolved.Skills {
		add(resource, SkillsResource)
	}
	for _, resource := range resolved.Prompts {
		add(resource, PromptsResource)
	}
	sort.SliceStable(groups, func(i, j int) bool {
		a, b := groups[i], groups[j]
		if a.Origin != b.Origin {
			return a.Origin < b.Origin
		}
		if a.Scope != b.Scope {
			return resourceScopeRank(a.Scope) < resourceScopeRank(b.Scope)
		}
		return a.Source.sourceLabel() < b.Source.sourceLabel()
	})
	for i := range groups {
		sort.SliceStable(groups[i].Subgroups, func(a, b int) bool { return groups[i].Subgroups[a].ResourceType < groups[i].Subgroups[b].ResourceType })
		for j := range groups[i].Subgroups {
			sort.SliceStable(groups[i].Subgroups[j].Items, func(a, b int) bool {
				return groups[i].Subgroups[j].Items[a].DisplayName < groups[i].Subgroups[j].Items[b].DisplayName
			})
		}
	}
	return groups
}
func resourceScopeRank(scope SourceScope) int {
	switch scope {
	case UserScope:
		return 0
	case ProjectScope:
		return 1
	default:
		return 2
	}
}

func relativeResourcePath(base, target string) string {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return target
	}
	return filepath.ToSlash(rel)
}
func stripResourcePatternMarker(s string) string {
	if len(s) > 0 && (s[0] == '!' || s[0] == '+' || s[0] == '-') {
		return s[1:]
	}
	return s
}
