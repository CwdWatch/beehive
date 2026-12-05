package core

import (
	"encoding/json"
	"os"
	"path/filepath"
)

func packageFilterForEntry(raw json.RawMessage) *PackageFilter {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return nil
	}
	f := &PackageFilter{}
	for key, target := range map[string]**[]string{"skills": &f.Skills, "prompts": &f.Prompts} {
		if b, ok := obj[key]; ok {
			var arr []string
			if json.Unmarshal(b, &arr) == nil {
				*target = &arr
			}
		}
	}
	return f
}
func collectPackageResources(root string, a *ResourceAccumulator, filter *PackageFilter, meta PathMetadata) bool {
	if filter == nil {
		if manifest := readBeehiveManifest(root); manifest != nil {
			for _, typ := range []ResourceType{SkillsResource, PromptsResource} {
				if manifest.entries(typ) != nil {
					addManifestPackageResources(root, typ, a, meta)
				}
			}
			return true
		}
	}
	has := false
	for _, typ := range []ResourceType{SkillsResource, PromptsResource} {
		var requested *[]string
		if filter != nil {
			if typ == SkillsResource {
				requested = filter.Skills
			} else {
				requested = filter.Prompts
			}
		}
		if filter != nil {
			if requested == nil {
				addDefaultPackageResources(root, typ, a, meta)
				continue
			}
			files := collectPackageManifestFiles(root, typ)
			if len(*requested) == 0 {
				for _, p := range files {
					d := DisabledBySettings
					a.mapFor(typ).Add(p, meta, &d)
				}
				continue
			}
			enabled := applyPatterns(files, *requested, root)
			for _, p := range files {
				var disabled *DisabledBy
				if !sliceContainsString(enabled, p) {
					d := DisabledBySettings
					disabled = &d
				}
				a.mapFor(typ).Add(p, meta, disabled)
			}
			continue
		}
		dir := filepath.Join(root, resourceTypeDirName(typ))
		if st, e := os.Stat(dir); e == nil && st.IsDir() {
			has = true
			for _, p := range collectResourceFiles(dir, typ) {
				a.mapFor(typ).Add(p, meta, nil)
			}
		}
	}
	if filter != nil {
		return true
	}
	return has
}
func collectPackageManifestFiles(root string, typ ResourceType) []string {
	manifest := readBeehiveManifest(root)
	if manifest != nil && manifest.entries(typ) != nil && len(*manifest.entries(typ)) > 0 {
		entries := *manifest.entries(typ)
		all := filesFromPackageManifest(entries, root, typ)
		patterns := overridePatterns(entries)
		if len(patterns) > 0 {
			return applyPatterns(all, patterns, root)
		}
		return all
	}
	return collectResourceFiles(filepath.Join(root, resourceTypeDirName(typ)), typ)
}
func filesFromPackageManifest(entries []string, root string, typ ResourceType) []string {
	var paths []string
	for _, entry := range entries {
		if isOverridePattern(entry) {
			continue
		}
		if hasGlobPattern(entry) {
			paths = append(paths, GlobPaths(entry, root)...)
		} else {
			paths = append(paths, LexicalResolve(root, entry))
		}
	}
	out := []string{}
	for _, p := range paths {
		if st, e := os.Stat(p); e == nil {
			if st.IsDir() {
				out = append(out, collectResourceFiles(p, typ)...)
			} else if (typ == SkillsResource && filepath.Ext(p) == ".md") || (typ == PromptsResource && filepath.Ext(p) == ".md") {
				out = append(out, p)
			}
		}
	}
	return out
}
func addManifestPackageResources(root string, typ ResourceType, a *ResourceAccumulator, meta PathMetadata) {
	m := readBeehiveManifest(root)
	if m == nil || m.entries(typ) == nil {
		return
	}
	entries := *m.entries(typ)
	files := filesFromPackageManifest(entries, root, typ)
	enabled := applyPatterns(files, overridePatterns(entries), root)
	for _, p := range files {
		if sliceContainsString(enabled, p) {
			a.mapFor(typ).Add(p, meta, nil)
		}
	}
}
func addDefaultPackageResources(root string, typ ResourceType, a *ResourceAccumulator, meta PathMetadata) {
	m := readBeehiveManifest(root)
	if m != nil && m.entries(typ) != nil {
		addManifestPackageResources(root, typ, a, meta)
		return
	}
	for _, p := range collectResourceFiles(filepath.Join(root, resourceTypeDirName(typ)), typ) {
		a.mapFor(typ).Add(p, meta, nil)
	}
}
