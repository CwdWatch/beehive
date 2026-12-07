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
	var targets []ConfiguredPackage
	for _, scope := range []UserOrProject{User, Project} {
		for _, raw := range m.effectivePackagesForScope(scope) {
			configuredSource, _ := packageEntrySource(raw)
			targets = append(targets, ConfiguredPackage{Source: configuredSource, Scope: scope})
		}
	}
	identity := ""
	if source != "" {
		identity = m.packageIdentityForInput(source)
	}
	var matching []ConfiguredPackage
	for _, target := range targets {
		if identity != "" && m.packageIdentity(target.Source, target.Scope) != identity {
			continue
		}
		matching = append(matching, target)
	}
	if source != "" && len(matching) == 0 {
		return fmt.Errorf("%s", buildNoMatchingPackageMessage(source, targets))
	}
	if PackagesOffline() || len(matching) == 0 {
		return nil
	}

	var npmTargets []npmUpdateTarget
	var gitTargets []ConfiguredPackage
	for _, target := range matching {
		parsed := ParsePackageSource(target.Source)
		switch {
		case parsed.Npm != nil && !parsed.Npm.Pinned:
			if m.shouldUpdateNpm(*parsed.Npm, target.Scope) {
				npmTargets = append(npmTargets, npmUpdateTarget{target.Source, *parsed.Npm, target.Scope})
			}
		case parsed.Git != nil && !parsed.Git.Pinned:
			gitTargets = append(gitTargets, target)
		}
	}
	for _, scope := range []UserOrProject{User, Project} {
		var specList []string
		var sources []string
		for _, target := range npmTargets {
			if target.scope == scope {
				specList = append(specList, target.parsed.Name+"@latest")
				sources = append(sources, target.source)
			}
		}
		if len(specList) == 0 {
			continue
		}
		label, message := sources[0], "Updating "+sources[0]+"..."
		if len(sources) > 1 {
			label = string(scope) + " npm packages"
			message = "Updating " + label + "..."
		}
		if err := m.withPackageProgressMessage(UpdateAction, label, message, func() error {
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
	for _, target := range gitTargets {
		parsed := ParsePackageSource(target.Source)
		if parsed.Git == nil {
			continue
		}
		if err := m.withPackageProgressMessage(UpdateAction, target.Source, "Updating "+target.Source+"...", func() error {
			return UpdateGit(*parsed.Git, SourceScope(target.Scope), m.cwd, m.agentDir, m.settings.Settings().npmCommand)
		}); err != nil {
			return err
		}
	}
	return nil
}

func buildNoMatchingPackageMessage(source string, configured []ConfiguredPackage) string {
	trimmed := strings.TrimSpace(source)
	for _, target := range configured {
		parsed := ParsePackageSource(target.Source)
		switch {
		case parsed.Npm != nil:
			if trimmed == parsed.Npm.Name || trimmed == parsed.Npm.Spec {
				return fmt.Sprintf("No matching package found for %s. Did you mean %s?", source, target.Source)
			}
		case parsed.Git != nil:
			shorthand := parsed.Git.Host + "/" + parsed.Git.Path
			withRef := parsed.Git.Ref != nil && trimmed == shorthand+"@"+*parsed.Git.Ref
			if trimmed == shorthand || withRef {
				return fmt.Sprintf("No matching package found for %s. Did you mean %s?", source, target.Source)
			}
		}
	}
	return fmt.Sprintf("No matching package found for %s", source)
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
