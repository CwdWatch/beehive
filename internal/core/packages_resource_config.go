package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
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
		if m.Scope == ScopeProject {
			word = "project"
		}
		return m.Source.sourceLabel() + " (" + word + ")"
	}
	switch m.Source.Kind {
	case "builtin":
		return "Built-in"
	case "auto":
		if m.Scope == ScopeProject {
			return "Project (.beehive)"
		}
		return "User (~/.beehive/)"
	default:
		if m.Scope == ScopeProject {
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
	if scope == ScopeProject {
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
	case ScopeUser:
		return 0
	case ScopeProject:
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

// ToggleResource persists one resource's enabled state in its owning settings scope.
func ToggleResource(settings *SettingsManager, cwd, agentDir string, item ResourceItem, enabled bool) (string, error) {
	if item.Metadata.Origin == PackageOrigin {
		return togglePackageResource(settings, item, enabled)
	}
	project := item.Metadata.Scope == ScopeProject
	pattern := topLevelResourcePattern(cwd, agentDir, item)
	written := "-" + pattern
	if enabled {
		written = "+" + pattern
	}
	scope := &settings.global
	sc := SettingsScopeGlobal
	if project {
		scope = &settings.project
		sc = SettingsScopeProject
	}
	values := scope.skills
	if item.ResourceType == PromptsResource {
		values = scope.prompts
	}
	next := make([]string, 0, len(values)+1)
	for _, entry := range values {
		if stripResourcePatternMarker(entry) != pattern {
			next = append(next, entry)
		}
	}
	next = append(next, written)
	var raw []byte
	var e error
	raw, e = marshalPackageResourceJSON(next)
	if e != nil {
		return "", e
	}
	key := "skills"
	if item.ResourceType == PromptsResource {
		key = "prompts"
	}
	if e = writePackageSettingsField(settings, sc, key, raw); e != nil {
		return "", e
	}
	return written, nil
}
func topLevelResourcePattern(cwd, agentDir string, item ResourceItem) string {
	base := agentDir
	if item.Metadata.Source.Kind == "builtin" && item.Metadata.BaseDir != "" {
		base = item.Metadata.BaseDir
	} else if item.Metadata.Scope == ScopeProject {
		base = filepath.Join(cwd, ConfigDirName)
	}
	return relativeResourcePath(base, item.Path)
}
func togglePackageResource(settings *SettingsManager, item ResourceItem, enabled bool) (string, error) {
	project := item.Metadata.Scope == ScopeProject
	scope := settings.global
	storeScope := SettingsScopeGlobal
	if project {
		scope = settings.project
		storeScope = SettingsScopeProject
	}
	packages := append([]json.RawMessage(nil), scope.packages...)
	source := item.Metadata.Source.sourceLabel()
	idx := -1
	var entry types.OrderedObject
	for i, raw := range packages {
		var str string
		if json.Unmarshal(raw, &str) == nil {
			if str == source {
				idx = i
				entry = types.NewOrderedObject()
				src, _ := marshalPackageResourceJSON(source)
				entry.Set("source", src)
				break
			}
			continue
		}
		obj := types.NewOrderedObject()
		if json.Unmarshal(raw, &obj) != nil {
			continue
		}
		var got string
		_ = json.Unmarshal(obj.Values["source"], &got)
		if got == source {
			idx = i
			entry = obj
			break
		}
	}
	if idx < 0 {
		return "", nil
	}
	pattern := relativeResourcePath(item.Metadata.BaseDir, item.Path)
	if item.Metadata.BaseDir == "" {
		pattern = filepath.Base(item.Path)
	}
	written := "-" + pattern
	if enabled {
		written = "+" + pattern
	}
	key := "skills"
	if item.ResourceType == PromptsResource {
		key = "prompts"
	}
	var old []json.RawMessage
	_ = json.Unmarshal(entry.Values[key], &old)
	next := make([]json.RawMessage, 0, len(old)+1)
	for _, raw := range old {
		var value string
		if json.Unmarshal(raw, &value) != nil || stripResourcePatternMarker(value) != pattern {
			next = append(next, raw)
		}
	}
	encoded, _ := marshalPackageResourceJSON(written)
	next = append(next, encoded)
	encoded, _ = marshalPackageResourceJSON(next)
	entry.Set(key, encoded)
	out, _ := marshalPackageResourceJSON(entry)
	packages[idx] = out
	packed, _ := marshalPackageResourceJSON(packages)
	if err := writePackageSettingsField(settings, storeScope, "packages", packed); err != nil {
		return "", err
	}
	return written, nil
}
func writePackageSettingsField(settings *SettingsManager, scope SettingsScope, key string, value json.RawMessage) error {
	var encodeErr error
	e := settings.storage.WithLock(scope, func(old *string) *string {
		doc := types.NewOrderedObject()
		if old != nil {
			if err := json.Unmarshal([]byte(*old), &doc); err != nil {
				encodeErr = err
				return old
			}
		}
		doc.Set(key, value)
		raw, err := marshalPackageResourceJSON(doc)
		var formatted bytes.Buffer
		if err == nil {
			err = json.Indent(&formatted, raw, "", "  ")
		}
		b := formatted.Bytes()
		if err != nil {
			encodeErr = err
			return old
		}
		s := settingsJSONUnescapeSerde(b)
		return &s
	})
	if e != nil {
		return e
	}
	if encodeErr != nil {
		return encodeErr
	}
	return settings.Reload()
}

func marshalPackageResourceJSON(value any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
