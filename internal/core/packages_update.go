package core

import (
	"fmt"
	"os"
	"strings"
)

// UpdatePackages updates unpinned configured npm and git packages. Local and
// explicitly pinned sources are intentionally left unchanged.
func (m *PackageManager) UpdatePackages(source string) error {
	if PackagesOffline() {
		return nil
	}
	var targets []ConfiguredPackage
	for _, p := range m.ListConfiguredPackages() {
		if source != "" && p.Source != source {
			continue
		}
		targets = append(targets, p)
	}
	if source != "" && len(targets) == 0 {
		return fmt.Errorf("Package %q is not configured", source)
	}
	for _, p := range targets {
		parsed := ParsePackageSource(p.Source)
		switch {
		case parsed.Npm != nil && !parsed.Npm.Pinned:
			cmd, args := NpmCommand(nil)
			latest, e := LatestNpmVersion(cmd, args, parsed.Npm.Name)
			if e != nil {
				continue
			}
			installed := m.GetInstalledPath(p.Source, p.Scope)
			if installed != nil {
				v := InstalledNpmVersion(*installed)
				if v != nil && strings.TrimSpace(*v) == strings.TrimSpace(latest) {
					continue
				}
			}
			if e = m.Remove(p.Source, p.Scope); e != nil {
				return e
			}
			if e = m.Install(p.Source, p.Scope); e != nil {
				return e
			}
		case parsed.Git != nil && !parsed.Git.Pinned:
			if e := UpdateGit(*parsed.Git, SourceScope(p.Scope), m.cwd, m.agentDir, nil); e != nil {
				return e
			}
		}
	}
	return nil
}
func (m *PackageManager) GlobalNpmRoot() string {
	if m.globalNpmRoot != "" {
		return m.globalNpmRoot
	}
	cmd, args := NpmCommand(nil)
	root, e := DiscoverGlobalNpmRoot(cmd, args)
	if e == nil {
		m.globalNpmRoot = root
	}
	return m.globalNpmRoot
}
func NpmOffline() bool { return os.Getenv("BEEHIVE_OFFLINE") == "1" }
