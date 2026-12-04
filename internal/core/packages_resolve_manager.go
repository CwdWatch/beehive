package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Resolve resolves configured and discovered resources, installing missing packages by default.
func (m *PackageManager) Resolve() (ResolvedPaths, error) { return m.ResolveWithOnMissing(nil) }
func (m *PackageManager) ResolveWithOnMissing(policy func(string) MissingSourceAction) (ResolvedPaths, error) {
	a := ResourceAccumulator{}
	sources := m.configuredSources()
	for _, pkg := range sources {
		parsed := ParsePackageSource(pkg.Source)
		root := ""
		switch {
		case parsed.Local != nil:
			root = ResolveLocalPackagePath(parsed.Local.Path, m.baseDir(pkg.Scope))
		case parsed.Git != nil:
			root = GitInstallPath(*parsed.Git, SourceScope(pkg.Scope), m.cwd, m.agentDir)
		case parsed.Npm != nil:
			if pkg.Scope == User {
				m.GlobalNpmRoot()
			}
			root = NpmInstallPath(*parsed.Npm, SourceScope(pkg.Scope), m.cwd, m.globalNpmRoot)
		}
		if parsed.Local == nil {
			_, statErr := os.Stat(root)
			needsInstall := statErr != nil
			if parsed.Npm != nil && parsed.Npm.Pinned {
				installed := InstalledNpmVersion(root)
				if installed == nil || pinnedNpmVersion(parsed.Npm.Spec) != *installed {
					needsInstall = true
				}
			}
			if needsInstall {
				action := InstallMissingSource
				if PackagesOffline() {
					action = SkipMissingSource
				} else if policy != nil {
					action = policy(pkg.Source)
				}
				switch action {
				case SkipMissingSource:
					continue
				case ErrorMissingSource:
					return ResolvedPaths{}, fmt.Errorf("missing package source: %s", pkg.Source)
				case InstallMissingSource:
					if err := m.Install(pkg.Source, pkg.Scope); err != nil {
						return ResolvedPaths{}, err
					}
				}
			}
		}
		st, e := os.Stat(root)
		if e != nil || !st.IsDir() {
			continue
		}
		meta := PathMetadata{Source: PackageResourceSource(pkg.Source), Scope: SourceScope(pkg.Scope), Origin: PackageOrigin, BaseDir: root}
		collectPackageResources(root, &a, m.packageFilter(pkg), meta)
	}
	for _, scope := range []UserOrProject{Project, User} {
		settings := m.settings.project
		base := m.baseDir(scope)
		if scope == User {
			settings = m.settings.global
		}
		for _, typ := range []ResourceType{SkillsResource, PromptsResource} {
			entries := settingsResourceArray(&settings, typ)
			plain, patterns := splitPatterns(entries)
			var paths []string
			for _, entry := range plain {
				p := entry
				if !filepath.IsAbs(p) {
					p = filepath.Join(base, p)
				}
				paths = append(paths, collectPackageResourceFiles(p, typ)...)
			}
			meta := PathMetadata{Source: LocalResourceSource, Scope: SourceScope(scope), Origin: TopLevelOrigin, BaseDir: base}
			enabled := applyPatterns(paths, patterns, base)
			for _, p := range paths {
				var disabled *DisabledBy
				if !containsString(enabled, p) {
					d := DisabledBySettings
					disabled = &d
				}
				a.mapFor(typ).Add(p, meta, disabled)
			}
		}
	}
	m.addAutoDiscoveredPackageResources(&a)
	return ToResolvedPaths(a), nil
}
func pinnedNpmVersion(spec string) string {
	_, version := ParseNpmSpec(spec)
	if version == nil {
		return ""
	}
	return *version
}

func (m *PackageManager) configuredSources() []ConfiguredPackage {
	var out []ConfiguredPackage
	seen := map[string]int{}
	for _, scope := range []UserOrProject{Project, User} {
		for _, raw := range m.PackagesForScope(scope) {
			source, _ := packageEntrySource(raw)
			if source == "" {
				continue
			}
			identity := m.packageIdentity(source, scope)
			pkg := ConfiguredPackage{Source: source, Scope: scope, Filtered: packageFilterForEntry(raw) != nil}
			if i, ok := seen[identity]; ok {
				if scope == Project {
					out[i] = pkg
				}
				continue
			}
			seen[identity] = len(out)
			out = append(out, pkg)
		}
	}
	return out
}
func (m *PackageManager) packageIdentity(source string, scope UserOrProject) string {
	p := ParsePackageSource(source)
	switch {
	case p.Npm != nil:
		return "npm:" + p.Npm.Name
	case p.Git != nil:
		return "git:" + p.Git.Host + "/" + p.Git.Path
	case p.Local != nil:
		return "local:" + ResolveLocalPackagePath(p.Local.Path, m.baseDir(scope))
	}
	return source
}
func collectPackageResourceFiles(path string, typ ResourceType) []string {
	st, e := os.Stat(path)
	if e != nil {
		return nil
	}
	if st.IsDir() {
		return collectResourceFiles(path, typ)
	}
	if st.Mode().IsRegular() && filepath.Ext(path) == ".md" {
		return []string{path}
	}
	return nil
}
func (m *PackageManager) packageFilter(pkg ConfiguredPackage) *PackageFilter {
	for _, raw := range m.PackagesForScope(pkg.Scope) {
		source, _ := packageEntrySource(raw)
		if source == pkg.Source {
			return packageFilterForEntry(raw)
		}
	}
	return nil
}
func packageEntryFilter(raw json.RawMessage) *PackageFilter       { return packageFilterForEntry(raw) }
func (m *PackageManager) packageDescription(source string) string { return strings.TrimSpace(source) }
