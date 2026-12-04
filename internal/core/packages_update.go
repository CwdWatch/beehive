package core

import (
	"fmt"
	"strings"
)

type npmUpdateTarget struct {
	source string
	parsed NpmSource
	scope  UserOrProject
}

func (m *PackageManager) UpdatePackages(source string) error {
	if PackagesOffline() {
		return nil
	}
	targets := m.ListConfiguredPackages()
	identity := ""
	if source != "" {
		identity = m.packageIdentity(source, User)
		found := false
		for _, p := range targets {
			if m.packageIdentity(p.Source, p.Scope) == identity {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("No matching package found for %s", source)
		}
	}
	var npmTargets []npmUpdateTarget
	var gitTargets []ConfiguredPackage
	for _, p := range targets {
		if identity != "" && m.packageIdentity(p.Source, p.Scope) != identity {
			continue
		}
		parsed := ParsePackageSource(p.Source)
		switch {
		case parsed.Npm != nil && !parsed.Npm.Pinned:
			if m.shouldUpdateNpm(*parsed.Npm, p.Scope) {
				npmTargets = append(npmTargets, npmUpdateTarget{p.Source, *parsed.Npm, p.Scope})
			}
		case parsed.Git != nil && !parsed.Git.Pinned:
			gitTargets = append(gitTargets, p)
		}
	}
	for _, scope := range []UserOrProject{User, Project} {
		var specList []string
		for _, target := range npmTargets {
			if target.scope == scope {
				specList = append(specList, target.parsed.Name+"@latest")
			}
		}
		if len(specList) == 0 {
			continue
		}
		if err := m.withPackageProgress(UpdateAction, strings.Join(specList, ", "), func() error {
			cmd, args := NpmCommand(m.settings.Settings().npmCommand)
			if scope == User {
				args = append(args, "install", "-g")
				args = append(args, specList...)
				return RunCommand(cmd, args, "")
			}
			root := ProjectNpmRoot(m.cwd)
			args = append(args, "install", "--prefix", root)
			args = append(args, specList...)
			return RunCommand(cmd, args, "")
		}); err != nil {
			return err
		}
	}
	for _, p := range gitTargets {
		parsed := ParsePackageSource(p.Source)
		if parsed.Git == nil {
			continue
		}
		if err := m.withPackageProgress(UpdateAction, p.Source, func() error {
			return UpdateGit(*parsed.Git, SourceScope(p.Scope), m.cwd, m.agentDir, m.settings.Settings().npmCommand)
		}); err != nil {
			return err
		}
	}
	return nil
}
func (m *PackageManager) shouldUpdateNpm(source NpmSource, scope UserOrProject) bool {
	path := m.GetInstalledPath("npm:"+source.Spec, scope)
	if path == nil {
		return true
	}
	installed := InstalledNpmVersion(*path)
	if installed == nil {
		return true
	}
	cmd, args := NpmCommand(m.settings.Settings().npmCommand)
	latest, e := LatestNpmVersion(cmd, args, source.Name)
	return e != nil || strings.TrimSpace(latest) != strings.TrimSpace(*installed)
}
func (m *PackageManager) GlobalNpmRoot() string {
	if m.globalNpmRoot != "" {
		return m.globalNpmRoot
	}
	cmd, args := NpmCommand(m.settings.Settings().npmCommand)
	root, e := DiscoverGlobalNpmRoot(cmd, args)
	if e == nil {
		m.globalNpmRoot = root
	}
	return m.globalNpmRoot
}
