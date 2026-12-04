package core

import (
	"encoding/json"
	"fmt"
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
type PackageManager struct {
	cwd, agentDir string
	settings      *SettingsManager
	globalNpmRoot string
	progress      func(ProgressEvent)
}

func NewPackageManager(cwd, agentDir string, settings *SettingsManager) *PackageManager {
	return &PackageManager{cwd: cwd, agentDir: agentDir, settings: settings}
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
	if e = m.settings.storage.WithLock(target, func(old *string) *string {
		var doc map[string]json.RawMessage
		if old != nil {
			_ = json.Unmarshal([]byte(*old), &doc)
		}
		if doc == nil {
			doc = map[string]json.RawMessage{}
		}
		doc["packages"] = raw
		b, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return old
		}
		s := string(b)
		return &s
	}); e != nil {
		return e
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
			var path *string
			if parsed := ParsePackageSource(src); parsed.Local != nil {
				p := ResolveLocalPackagePath(src, m.baseDir(scope))
				path = &p
			}
			out = append(out, ConfiguredPackage{Source: src, Scope: scope, Filtered: filtered, InstalledPath: path})
		}
	}
	return out
}
func (m *PackageManager) baseDir(scope UserOrProject) string {
	if scope == Project {
		return m.cwd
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
		root := m.globalNpmRoot
		if scope == Project {
			root = ProjectNpmRoot(m.cwd)
		}
		path = NpmInstallPath(*p.Npm, SourceScope(scope), m.cwd, root)
	default:
		return nil
	}
	return &path
}
func (m *PackageManager) Install(source string, scope UserOrProject) error {
	parsed := ParsePackageSource(source)
	var e error
	switch {
	case parsed.Local != nil:
		p := ResolveLocalPackagePath(source, m.baseDir(scope))
		if _, e = os.Stat(p); e != nil {
			return fmt.Errorf("local package path does not exist: %s", p)
		}
	case parsed.Git != nil:
		e = InstallGit(*parsed.Git, SourceScope(scope), m.cwd, m.agentDir, nil)
	case parsed.Npm != nil:
		e = InstallNpm(*parsed.Npm, SourceScope(scope), m.cwd, m.globalNpmRoot, nil)
	}
	return e
}
func (m *PackageManager) Remove(source string, scope UserOrProject) error {
	p := ParsePackageSource(source)
	switch {
	case p.Git != nil:
		return RemoveGit(*p.Git, SourceScope(scope), m.cwd, m.agentDir)
	case p.Npm != nil:
		return RemoveNpm(*p.Npm, SourceScope(scope), m.cwd, m.globalNpmRoot, nil)
	}
	return nil
}
func (m *PackageManager) AddSourceToSettings(source string, scope UserOrProject) error {
	items := m.PackagesForScope(scope)
	for _, r := range items {
		s, _ := packageEntrySource(r)
		if s == source {
			return nil
		}
	}
	raw, _ := json.Marshal(source)
	items = append(items, raw)
	return m.SetPackagesForScope(scope, items)
}
func (m *PackageManager) RemoveSourceFromSettings(source string, scope UserOrProject) error {
	items := m.PackagesForScope(scope)
	out := items[:0]
	for _, r := range items {
		s, _ := packageEntrySource(r)
		if s != source {
			out = append(out, r)
		}
	}
	return m.SetPackagesForScope(scope, out)
}
func (m *PackageManager) InstallAndPersist(source string, scope UserOrProject) error {
	if e := m.Install(source, scope); e != nil {
		return e
	}
	return m.AddSourceToSettings(source, scope)
}
func (m *PackageManager) RemoveAndPersist(source string, scope UserOrProject) (bool, error) {
	if e := m.Remove(source, scope); e != nil {
		return false, e
	}
	before := len(m.PackagesForScope(scope))
	if e := m.RemoveSourceFromSettings(source, scope); e != nil {
		return false, e
	}
	return before > len(m.PackagesForScope(scope)), nil
}
