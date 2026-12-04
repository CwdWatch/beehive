package core

import (
	"os"
	"path/filepath"
)

// Resolve gathers configured package and settings resources in precedence order.
func (m *PackageManager) Resolve() (ResolvedPaths, error) {
	a := ResourceAccumulator{}
	for _, scope := range []UserOrProject{Project, User} {
		s := m.settings.project
		if scope == User {
			s = m.settings.global
		}
		base := m.baseDir(scope)
		for _, typ := range []ResourceType{SkillsResource, PromptsResource} {
			meta := PathMetadata{Source: LocalResourceSource, Scope: SourceScope(scope), Origin: TopLevelOrigin, BaseDir: base}
			for _, entry := range settingsResourceArray(&s, typ) {
				p := entry
				if !filepath.IsAbs(p) {
					p = filepath.Join(base, p)
				}
				st, e := os.Stat(p)
				if e != nil {
					continue
				}
				if st.IsDir() {
					for _, f := range collectResourceFiles(p, typ) {
						a.mapFor(typ).Add(f, meta, nil)
					}
				} else {
					a.mapFor(typ).Add(p, meta, nil)
				}
			}
		}
	}
	m.addAutoDiscoveredPackageResources(&a)
	for _, pkg := range m.ListConfiguredPackages() {
		parsed := ParsePackageSource(pkg.Source)
		var root string
		switch {
		case parsed.Local != nil:
			root = ResolveLocalPackagePath(parsed.Local.Path, m.baseDir(pkg.Scope))
		case parsed.Git != nil:
			root = GitInstallPath(*parsed.Git, SourceScope(pkg.Scope), m.cwd, m.agentDir)
		case parsed.Npm != nil:
			root = NpmInstallPath(*parsed.Npm, SourceScope(pkg.Scope), m.cwd, m.globalNpmRoot)
		}
		st, e := os.Stat(root)
		if e != nil || !st.IsDir() {
			continue
		}
		meta := PathMetadata{Source: PackageResourceSource(pkg.Source), Scope: SourceScope(pkg.Scope), Origin: PackageOrigin, BaseDir: root}
		for _, typ := range []ResourceType{SkillsResource, PromptsResource} {
			for _, path := range collectPackageResourcePaths(root, typ) {
				a.mapFor(typ).Add(path, meta, nil)
			}
		}
	}
	return ToResolvedPaths(a), nil
}
