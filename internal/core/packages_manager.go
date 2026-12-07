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
func (m *PackageManager) CWD() string                               { return m.cwd }
func (m *PackageManager) AgentDir() string                          { return m.agentDir }
func (m *PackageManager) SettingsNpmCommand() []string {
	return append([]string(nil), m.settings.Settings().npmCommand...)
}
func (m *PackageManager) BundledSkillsDir() *string {
	if m.bundledSkillsDir == "" {
		return nil
	}
	return stringPointer(m.bundledSkillsDir)
}
func (m *PackageManager) EnableBuiltinSkills() bool { return m.settings.GetEnableBuiltinSkills() }
func (m *PackageManager) ExtraBuiltinSkillOverrides() []string {
	return append([]string(nil), m.extraBuiltinSkillOverrides...)
}
func (m *PackageManager) BundledWebsearchEnabled() bool {
	settings := m.settings.Settings()
	if settings.bundledSkills != nil && settings.bundledSkills.Websearch != nil {
		return *settings.bundledSkills.Websearch
	}
	provider := m.settings.GetWebSearchProvider()
	var ambient *string
	if key := provider.APIKeyEnv(); key != nil {
		if value, ok := os.LookupEnv(*key); ok && strings.TrimSpace(value) != "" {
			ambient = &value
		}
	}
	return websearchEnabledByCredential(m.agentDir, provider, ambient)
}
func websearchEnabledByCredential(agentDir string, provider WebSearchProvider, ambient *string) bool {
	if ambient != nil && strings.TrimSpace(*ambient) != "" {
		return true
	}
	data, err := os.ReadFile(filepath.Join(agentDir, "auth.json"))
	if err != nil {
		return false
	}
	var credentials AuthStorageData
	if json.Unmarshal(data, &credentials) != nil {
		return false
	}
	if provider.APIKeyEnv() != nil {
		if _, ok := credentials.Credential(string(provider)); ok {
			return true
		}
	}
	if provider == WebSearchProviderClaude {
		if c, ok := credentials.Credential("anthropic"); ok && c.Type == "oauth" {
			return true
		}
	}
	if c, ok := credentials.Credential(OPENAI_CODEX_PROVIDER_ID); ok && c.Type == "oauth" {
		return true
	}
	return false
}
func (m *PackageManager) emitPackageProgress(e ProgressEvent) {
	if m.progress != nil {
		m.progress(e)
	}
}
func (m *PackageManager) PackagesForScope(scope UserOrProject) []json.RawMessage {
	if scope == Project {
		return m.settings.ProjectPackagesForRemoval()
	}
	return append([]json.RawMessage(nil), m.effectivePackagesForScope(scope)...)
}

func (m *PackageManager) effectivePackagesForScope(scope UserOrProject) []json.RawMessage {
	if scope == Project {
		return m.settings.project.packages
	}
	return m.settings.global.packages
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
	if scope == Project {
		target = SettingsScopeProject
	}
	var encodeErr error
	if e = m.settings.storage.WithLock(target, func(old *string) *string {
		doc := types.NewOrderedObject()
		if old != nil {
			if err := json.Unmarshal([]byte(*old), &doc); err != nil {
				encodeErr = err
				return old
			}
		}
		migrateSettingsDocument(&doc)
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
		for _, raw := range m.effectivePackagesForScope(scope) {
			src, filtered := packageEntrySource(raw)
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
	return m.withPackageProgressMessage(InstallAction, source, "Installing "+source+"...", func() error {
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
	return m.withPackageProgressMessage(RemoveAction, source, "Removing "+source+"...", func() error {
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
		if m.packageIdentity(existing, scope) == m.packageIdentityForInput(source) {
			return false, nil
		}
	}
	stored := source
	if parsed := ParsePackageSource(source); parsed.Local != nil {
		stored = PathRelative(m.baseDir(scope), ResolveLocalPackagePath(parsed.Local.Path, m.cwd))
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
		if m.packageIdentity(existing, scope) != m.packageIdentityForInput(source) {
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

func (m *PackageManager) packageIdentityForInput(source string) string {
	parsed := ParsePackageSource(source)
	switch {
	case parsed.Npm != nil:
		return "npm:" + parsed.Npm.Name
	case parsed.Git != nil:
		return "git:" + parsed.Git.Host + "/" + parsed.Git.Path
	case parsed.Local != nil:
		return "local:" + ResolveLocalPackagePath(parsed.Local.Path, m.cwd)
	default:
		return source
	}
}

func (m *PackageManager) withPackageProgress(action ProgressAction, source string, operation func() error) error {
	return m.withPackageProgressMessage(action, source, "Working on "+source+"...", operation)
}

func (m *PackageManager) withPackageProgressMessage(action ProgressAction, source, message string, operation func() error) error {
	m.emitPackageProgress(ProgressEvent{Kind: ProgressStart, Action: action, Source: source, Message: stringPointer(message)})
	if err := operation(); err != nil {
		m.emitPackageProgress(ProgressEvent{Kind: ProgressError, Action: action, Source: source, Message: stringPointer(err.Error())})
		return err
	}
	m.emitPackageProgress(ProgressEvent{Kind: ProgressComplete, Action: action, Source: source})
	return nil
}
