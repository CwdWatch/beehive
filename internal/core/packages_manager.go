package core

import (
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"os"
	"path/filepath"
	"strings"
)

type ProgressAction uint8

const (
	InstallAction ProgressAction = iota
	RemoveAction
	UpdateAction
	CloneAction
	PullAction
)

type ProgressEventKind uint8

const (
	ProgressStart ProgressEventKind = iota
	ProgressComplete
	ProgressError
)

type ProgressEvent struct {
	Kind    ProgressEventKind
	Action  ProgressAction
	Source  string
	Message *string
}
type ConfiguredPackage struct {
	Source        string
	Scope         UserOrProject
	Filtered      bool
	InstalledPath *string
}
type BundledSkillsDir struct {
	Directory string
	Disabled  bool
}
type PackageManagerOptions struct {
	CWD, AgentDir              string
	Settings                   *SettingsManager
	BundledSkillsDir           BundledSkillsDir
	ExtraBuiltinSkillOverrides []string
}

type PackageManager struct {
	cwd, agentDir              string
	settings                   *SettingsManager
	globalNpmRoot              string
	progress                   func(ProgressEvent)
	bundledSkillsDir           string
	extraBuiltinSkillOverrides []string
}

func NewPackageManager(cwd, agentDir string, settings *SettingsManager) *PackageManager {
	return NewPackageManagerWithOptions(PackageManagerOptions{CWD: cwd, AgentDir: agentDir, Settings: settings})
}
func NewPackageManagerWithOptions(options PackageManagerOptions) *PackageManager {
	bundled := GetBundledSkillsDir()
	if options.BundledSkillsDir.Disabled {
		bundled = ""
	} else if options.BundledSkillsDir.Directory != "" {
		bundled = options.BundledSkillsDir.Directory
	}
	return &PackageManager{cwd: options.CWD, agentDir: options.AgentDir, settings: options.Settings, bundledSkillsDir: bundled, extraBuiltinSkillOverrides: append([]string(nil), options.ExtraBuiltinSkillOverrides...)}
}
func (m *PackageManager) Settings() *SettingsManager                { return m.settings }
func (m *PackageManager) ReloadSettings() error                     { return m.settings.Reload() }
func (m *PackageManager) SetProgressCallback(f func(ProgressEvent)) { m.progress = f }
func (m *PackageManager) emitPackageProgress(e ProgressEvent) {
	if m.progress != nil {
		m.progress(e)
	}
}
func (m *PackageManager) PackagesForScope(scope UserOrProject) []json.RawMessage {
	v := m.settings.global
	if scope == Project {
		v = m.settings.project
	}
	return append([]json.RawMessage(nil), v.packages...)
}
func packageEntrySource(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, false
	}
	var x struct {
		Source string `json:"source"`
	}
	if json.Unmarshal(raw, &x) == nil {
		return x.Source, true
	}
	return "", false
}
func (m *PackageManager) SetPackagesForScope(scope UserOrProject, items []json.RawMessage) error {
	raw, e := json.Marshal(items)
	if e != nil {
		return e
	}
	target := SettingsScopeGlobal
	settings := &m.settings.global
	if scope == Project {
		target = SettingsScopeProject
		settings = &m.settings.project
	}
	settings.packages = append([]json.RawMessage(nil), items...)
	var encodeErr error
	if e = m.settings.storage.WithLock(target, func(old *string) *string {
		doc := types.NewOrderedObject()
		if old != nil {
			if err := json.Unmarshal([]byte(*old), &doc); err != nil {
				encodeErr = err
				return old
			}
		}
		doc.Set("packages", raw)
		b, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			encodeErr = err
			return old
		}
		s := string(b)
		return &s
	}); e != nil {
		return e
	}
	if encodeErr != nil {
		return encodeErr
	}
	return m.settings.Reload()
}
func (m *PackageManager) ListConfiguredPackages() []ConfiguredPackage {
	out := []ConfiguredPackage{}
	for _, scope := range []UserOrProject{User, Project} {
		for _, raw := range m.PackagesForScope(scope) {
			src, filtered := packageEntrySource(raw)
			if src == "" {
				continue
			}
			path := m.GetInstalledPath(src, scope)
			out = append(out, ConfiguredPackage{Source: src, Scope: scope, Filtered: filtered, InstalledPath: path})
		}
	}
	return out
}
func (m *PackageManager) baseDir(scope UserOrProject) string {
	if scope == Project {
		return filepath.Join(m.cwd, ConfigDirName)
	}
	return m.agentDir
}
func ResolveLocalPackagePath(source, base string) string {
	p := source
	if strings.HasPrefix(p, "~/") {
		if h, e := os.UserHomeDir(); e == nil {
			p = filepath.Join(h, p[2:])
		}
	}
	return LexicalResolve(base, p)
}
func (m *PackageManager) GetInstalledPath(source string, scope UserOrProject) *string {
	p := ParsePackageSource(source)
	var path string
	switch {
	case p.Local != nil:
		path = ResolveLocalPackagePath(p.Local.Path, m.baseDir(scope))
	case p.Git != nil:
		path = GitInstallPath(*p.Git, SourceScope(scope), m.cwd, m.agentDir)
	case p.Npm != nil:
		root := ProjectNpmRoot(m.cwd)
		if scope == User {
			root = m.GlobalNpmRoot()
		}
		path = NpmInstallPath(*p.Npm, SourceScope(scope), m.cwd, root)
	default:
		return nil
	}
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	return &path
}
func (m *PackageManager) Install(source string, scope UserOrProject) error {
	return m.withPackageProgress(InstallAction, source, func() error {
		parsed := ParsePackageSource(source)
		configured := m.settings.Settings().npmCommand
		switch {
		case parsed.Local != nil:
			path := ResolveLocalPackagePath(parsed.Local.Path, m.cwd)
			if _, err := os.Stat(path); err != nil {
				return fmt.Errorf("Path does not exist: %s", path)
			}
			return nil
		case parsed.Git != nil:
			return InstallGit(*parsed.Git, SourceScope(scope), m.cwd, m.agentDir, configured)
		case parsed.Npm != nil:
			return InstallNpm(*parsed.Npm, SourceScope(scope), m.cwd, m.GlobalNpmRoot(), configured)
		default:
			return nil
		}
	})
}
func (m *PackageManager) Remove(source string, scope UserOrProject) error {
	return m.withPackageProgress(RemoveAction, source, func() error {
		p := ParsePackageSource(source)
		switch {
		case p.Git != nil:
			return RemoveGit(*p.Git, SourceScope(scope), m.cwd, m.agentDir)
		case p.Npm != nil:
			return RemoveNpm(*p.Npm, SourceScope(scope), m.cwd, m.GlobalNpmRoot(), m.settings.Settings().npmCommand)
		default:
			return nil
		}
	})
}
func (m *PackageManager) AddSourceToSettings(source string, scope UserOrProject) (bool, error) {
	items := m.PackagesForScope(scope)
	for _, raw := range items {
		existing, _ := packageEntrySource(raw)
		if m.packageIdentity(existing, scope) == m.packageIdentity(source, scope) {
			return false, nil
		}
	}
	stored := source
	if ParsePackageSource(source).Local != nil {
		stored = PathRelative(m.baseDir(scope), ResolveLocalPackagePath(source, m.cwd))
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return false, err
	}
	items = append(items, raw)
	return true, m.SetPackagesForScope(scope, items)
}
func (m *PackageManager) RemoveSourceFromSettings(source string, scope UserOrProject) (bool, error) {
	items := m.PackagesForScope(scope)
	out := make([]json.RawMessage, 0, len(items))
	for _, raw := range items {
		existing, _ := packageEntrySource(raw)
		if m.packageIdentity(existing, scope) != m.packageIdentity(source, scope) {
			out = append(out, raw)
		}
	}
	if len(out) == len(items) {
		return false, nil
	}
	return true, m.SetPackagesForScope(scope, out)
}
func (m *PackageManager) InstallAndPersist(source string, scope UserOrProject) error {
	if err := m.Install(source, scope); err != nil {
		return err
	}
	_, err := m.AddSourceToSettings(source, scope)
	return err
}
func (m *PackageManager) RemoveAndPersist(source string, scope UserOrProject) (bool, error) {
	if err := m.Remove(source, scope); err != nil {
		return false, err
	}
	return m.RemoveSourceFromSettings(source, scope)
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

func (m *PackageManager) withPackageProgress(action ProgressAction, source string, operation func() error) error {
	m.emitPackageProgress(ProgressEvent{Kind: ProgressStart, Action: action, Source: source, Message: stringPointer("Working on " + source + "...")})
	if err := operation(); err != nil {
		m.emitPackageProgress(ProgressEvent{Kind: ProgressError, Action: action, Source: source, Message: stringPointer(err.Error())})
		return err
	}
	m.emitPackageProgress(ProgressEvent{Kind: ProgressComplete, Action: action, Source: source})
	return nil
}
func stringPointer(value string) *string { return &value }
