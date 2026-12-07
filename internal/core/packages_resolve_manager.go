package core

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

func (m *PackageManager) Resolve() (ResolvedPaths, error) { return m.ResolveWithOnMissing(nil) }

func (m *PackageManager) ResolveWithOnMissing(policy func(string) MissingSourceAction) (ResolvedPaths, error) {
	accumulator := ResourceAccumulator{}
	for _, pkg := range m.configuredSources() {
		parsed := ParsePackageSource(pkg.Source)
		meta := PathMetadata{Source: PackageResourceSource(pkg.Source), Scope: SourceScope(pkg.Scope), Origin: PackageOrigin}
		switch {
		case parsed.Local != nil:
			base := m.baseDir(pkg.Scope)
			root := ResolveLocalPackagePath(parsed.Local.Path, base)
			if stat, err := os.Stat(root); err == nil && stat.IsDir() {
				meta.BaseDir = root
				collectPackageResources(root, &accumulator, m.packageFilter(pkg), meta)
			}
		case parsed.Npm != nil:
			root := NpmInstallPath(*parsed.Npm, SourceScope(pkg.Scope), m.cwd, m.GlobalNpmRoot())
			needsInstall := !pathExists(root)
			if parsed.Npm.Pinned && !installedNpmMatchesPinnedVersion(*parsed.Npm, root) {
				needsInstall = true
			}
			if needsInstall {
				installed, err := m.installMissing(pkg.Source, SourceScope(pkg.Scope), policy)
				if err != nil {
					return ResolvedPaths{}, err
				}
				if !installed {
					continue
				}
			}
			meta.BaseDir = root
			collectPackageResources(root, &accumulator, m.packageFilter(pkg), meta)
		case parsed.Git != nil:
			root := GitInstallPath(*parsed.Git, SourceScope(pkg.Scope), m.cwd, m.agentDir)
			if !pathExists(root) {
				installed, err := m.installMissing(pkg.Source, SourceScope(pkg.Scope), policy)
				if err != nil {
					return ResolvedPaths{}, err
				}
				if !installed {
					continue
				}
			} else if SourceScope(pkg.Scope) == ScopeTemporary && !parsed.Git.Pinned && !PackagesOffline() {
				m.refreshTemporaryGitSource(*parsed.Git, pkg.Source)
			}
			meta.BaseDir = root
			collectPackageResources(root, &accumulator, m.packageFilter(pkg), meta)
		}
	}
	for _, scope := range []UserOrProject{Project, User} {
		settings := m.settings.project
		if scope == User {
			settings = m.settings.global
		}
		base := m.baseDir(scope)
		for _, typ := range []ResourceType{SkillsResource, PromptsResource} {
			entries := settingsResourceArray(&settings, typ)
			if len(entries) == 0 {
				continue
			}
			plain, patterns := splitPatterns(entries)
			resolved := make([]string, 0, len(plain))
			for _, entry := range plain {
				resolved = append(resolved, ResolveLocalPackagePath(entry, base))
			}
			paths := collectFilesFromPaths(resolved, typ)
			enabled := applyPatterns(paths, patterns, base)
			meta := PathMetadata{Source: LocalResourceSource, Scope: SourceScope(scope), Origin: TopLevelOrigin, BaseDir: base}
			for _, path := range paths {
				var disabled *DisabledBy
				if !sliceContainsString(enabled, path) {
					reason := DisabledBySettings
					disabled = &reason
				}
				accumulator.mapFor(typ).Add(path, meta, disabled)
			}
		}
	}
	m.addAutoDiscoveredPackageResources(&accumulator)
	return ToResolvedPaths(accumulator), nil
}

func pinnedNpmVersion(spec string) string {
	_, version := ParseNpmSpec(spec)
	if version == nil {
		return ""
	}
	return *version
}

func installedNpmMatchesPinnedVersion(source NpmSource, installedPath string) bool {
	installed := InstalledNpmVersion(installedPath)
	if installed == nil {
		return false
	}
	version := pinnedNpmVersion(source.Spec)
	return version != "" && version == *installed
}

func (m *PackageManager) configuredSources() []ConfiguredPackage {
	var out []ConfiguredPackage
	seen := make(map[string]int)
	for _, scope := range []UserOrProject{Project, User} {
		packages := m.settings.project.packages
		if scope == User {
			packages = m.settings.global.packages
		}
		for _, raw := range packages {
			source, object := packageEntrySource(raw)
			identity := m.packageIdentity(source, scope)
			pkg := ConfiguredPackage{Source: source, Scope: scope, Filtered: object}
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
	parsed := ParsePackageSource(source)
	switch {
	case parsed.Npm != nil:
		return "npm:" + parsed.Npm.Name
	case parsed.Git != nil:
		return "git:" + parsed.Git.Host + "/" + parsed.Git.Path
	case parsed.Local != nil:
		return "local:" + ResolveLocalPackagePath(parsed.Local.Path, m.baseDir(scope))
	default:
		return source
	}
}

func collectFilesFromPaths(paths []string, typ ResourceType) []string {
	var files []string
	for _, path := range paths {
		stat, err := os.Stat(path)
		if err != nil {
			continue
		}
		if stat.IsDir() {
			files = append(files, collectResourceFiles(path, typ)...)
		} else if stat.Mode().IsRegular() {
			files = append(files, path)
		}
	}
	return files
}

func collectPackageResourceFiles(path string, typ ResourceType) []string {
	return collectFilesFromPaths([]string{path}, typ)
}

func (m *PackageManager) installMissing(source string, scope SourceScope, policy func(string) MissingSourceAction) (bool, error) {
	if PackagesOffline() {
		return false, nil
	}
	if policy != nil {
		switch policy(source) {
		case SkipMissingSource:
			return false, nil
		case ErrorMissingSource:
			return false, fmt.Errorf("Missing source: %s", source)
		case InstallMissingSource:
		}
	}
	parsed := ParsePackageSource(source)
	switch {
	case parsed.Npm != nil:
		return true, InstallNpm(*parsed.Npm, scope, m.cwd, m.GlobalNpmRoot(), m.settings.Settings().npmCommand)
	case parsed.Git != nil:
		return true, InstallGit(*parsed.Git, scope, m.cwd, m.agentDir, m.settings.Settings().npmCommand)
	default:
		return true, nil
	}
}

func (m *PackageManager) refreshTemporaryGitSource(source GitSource, sourceText string) {
	command := m.settings.Settings().npmCommand
	_ = m.withPackageProgressMessage(PullAction, sourceText, "Refreshing "+sourceText+"...", func() error {
		return UpdateGit(source, ScopeTemporary, m.cwd, m.agentDir, command)
	})
}

func (m *PackageManager) packageFilter(pkg ConfiguredPackage) *PackageFilter {
	packages := m.settings.project.packages
	if pkg.Scope == User {
		packages = m.settings.global.packages
	}
	for _, raw := range packages {
		source, _ := packageEntrySource(raw)
		if source == pkg.Source {
			return packageFilterForEntry(raw)
		}
	}
	return nil
}

func packageEntryFilter(raw json.RawMessage) *PackageFilter       { return packageFilterForEntry(raw) }
func (m *PackageManager) packageDescription(source string) string { return strings.TrimSpace(source) }
