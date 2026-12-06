package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/daemon"
	"github.com/csmoke66/beehive/internal/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// CliClientSettings exposes persisted settings to headless/client surfaces.
type CliClientSettings struct{ Cwd, AgentDir string }

func NewCliClientSettings(cwd, agentDir string) *CliClientSettings {
	return &CliClientSettings{Cwd: cwd, AgentDir: agentDir}
}
func (s *CliClientSettings) manager() *core.SettingsManager {
	return core.NewSettingsManager(core.NewFileSettingsStorage(s.Cwd, s.AgentDir))
}
func (s *CliClientSettings) ShowImages() bool             { return s.manager().GetShowImages() }
func (s *CliClientSettings) SetShowImages(v bool) error   { return s.manager().SetShowImages(v) }
func (s *CliClientSettings) QuietStartup() bool           { return s.manager().GetQuietStartup() }
func (s *CliClientSettings) SetQuietStartup(v bool) error { return s.manager().SetQuietStartup(v) }
func (s *CliClientSettings) EditorPaddingX() uint64       { return s.manager().GetEditorPaddingX() }
func (s *CliClientSettings) SetEditorPaddingX(v uint64) error {
	return s.manager().SetEditorPaddingX(v)
}
func (s *CliClientSettings) AutocompleteMaxVisible() uint64 {
	return s.manager().GetAutocompleteMaxVisible()
}
func (s *CliClientSettings) SetAutocompleteMaxVisible(v uint64) error {
	return s.manager().SetAutocompleteMaxVisible(v)
}
func (s *CliClientSettings) EnableSkillCommands() bool { return s.manager().GetEnableSkillCommands() }
func (s *CliClientSettings) SetEnableSkillCommands(v bool) error {
	return s.manager().SetEnableSkillCommands(v)
}
func (s *CliClientSettings) EnableBuiltinSkills() bool { return s.manager().GetEnableBuiltinSkills() }
func (s *CliClientSettings) SetEnableBuiltinSkills(v bool) error {
	return s.manager().SetEnableBuiltinSkills(v)
}
func (s *CliClientSettings) ShowHardwareCursor() bool { return s.manager().GetShowHardwareCursor() }
func (s *CliClientSettings) SetShowHardwareCursor(v bool) error {
	return s.manager().SetShowHardwareCursor(v)
}
func (s *CliClientSettings) EmojiShortcodes() bool { return s.manager().GetEmojiShortcodes() }
func (s *CliClientSettings) SetEmojiShortcodes(v bool) error {
	return s.manager().SetEmojiShortcodes(v)
}
func (s *CliClientSettings) TelemetryEnabled() bool { return s.manager().GetTelemetryEnabled() }
func (s *CliClientSettings) SetTelemetryEnabled(v bool) error {
	return s.manager().SetTelemetryEnabled(v)
}
func (s *CliClientSettings) ShowTerminalProgress() bool { return s.manager().GetShowTerminalProgress() }
func (s *CliClientSettings) SetShowTerminalProgress(v bool) error {
	return s.manager().SetShowTerminalProgress(v)
}
func (s *CliClientSettings) ImageAutoResize() bool { return s.manager().GetImageAutoResize() }
func (s *CliClientSettings) SetImageAutoResize(v bool) error {
	return s.manager().SetImageAutoResize(v)
}
func (s *CliClientSettings) BlockImages() bool           { return s.manager().GetBlockImages() }
func (s *CliClientSettings) SetBlockImages(v bool) error { return s.manager().SetBlockImages(v) }

func (s *CliClientSettings) ClearOnShrink() bool           { return s.manager().GetClearOnShrink() }
func (s *CliClientSettings) SetClearOnShrink(v bool) error { return s.manager().SetClearOnShrink(v) }
func (s *CliClientSettings) IdleEvictionMinutes() string   { return s.manager().GetIdleEvictionMinutes() }
func (s *CliClientSettings) SetIdleEvictionMinutes(v string) error {
	return s.manager().SetIdleEvictionMinutes(v)
}
func (s *CliClientSettings) MermaidRenderingMode() string {
	return s.manager().GetMermaidRenderingMode()
}
func (s *CliClientSettings) SetMermaidRenderingMode(v string) error {
	return s.manager().SetMermaidRenderingMode(v)
}
func (s *CliClientSettings) TreeFilterMode() string { return s.manager().GetTreeFilterMode() }
func (s *CliClientSettings) SetTreeFilterMode(v string) error {
	return s.manager().SetTreeFilterMode(v)
}
func (s *CliClientSettings) ChatDetail() string           { return s.manager().GetChatDetail() }
func (s *CliClientSettings) SetChatDetail(v string) error { return s.manager().SetChatDetail(v) }
func (s *CliClientSettings) HarnessRefinements() bool     { return s.manager().GetHarnessRefinements() }
func (s *CliClientSettings) SetHarnessRefinements(v bool) error {
	return s.manager().SetHarnessRefinements(v)
}
func (s *CliClientSettings) FactoryEnabled() bool           { return s.manager().GetFactoryEnabled() }
func (s *CliClientSettings) SetFactoryEnabled(v bool) error { return s.manager().SetFactoryEnabled(v) }
func (s *CliClientSettings) WarningsAnthropicExtraUsage() bool {
	return s.manager().GetWarningsAnthropicExtraUsage()
}
func (s *CliClientSettings) SetWarningsAnthropicExtraUsage(v bool) error {
	return s.manager().SetWarningsAnthropicExtraUsage(v)
}
func (s *CliClientSettings) ImageModel() *string { return s.manager().GetImageModel() }

// HarnessEntries returns global entries and, for a persisted session, its local and group entries.
func (s *CliClientSettings) HarnessEntries(sessionFile *string) ([]map[string]any, error) {
	rows, err := readHarnessEntries(core.GetGlobalHarnessStateDir(s.AgentDir), core.HarnessScopeGlobal)
	if err != nil {
		return nil, err
	}
	if sessionFile == nil {
		return rows, nil
	}
	artifact, err := sessionArtifactDirForLog(*sessionFile)
	if err != nil {
		return nil, err
	}
	local, err := readHarnessEntries(core.GetLocalHarnessStateDir(artifact), core.HarnessScopeLocal)
	if err != nil {
		return nil, err
	}
	rows = append(rows, local...)
	if lookup, ok := core.GroupLookupForArtifactDir(s.AgentDir, artifact); ok {
		if group, ok := lookup.Resolve(); ok {
			g, err := readHarnessEntries(group.Dir, core.HarnessScopeGroup)
			if err != nil {
				return nil, err
			}
			for _, row := range g {
				row["group"] = group.Name
				rows = append(rows, row)
			}
		}
	}
	return rows, nil
}
func readHarnessEntries(dir string, scope core.HarnessScope) ([]map[string]any, error) {
	path := core.GetHarnessStatePath(dir)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return []map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	var doc map[string]json.RawMessage
	var entries map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil || doc == nil || json.Unmarshal(doc["entries"], &entries) != nil || entries == nil {
		return nil, fmt.Errorf("malformed harness state at %s: expected an entries object", path)
	}
	rows := []map[string]any{}
	for _, kind := range []string{"prompt", "memory", "skill", "subagent", "factory"} {
		raw, ok := entries[kind]
		if !ok {
			continue
		}
		var records map[string]json.RawMessage
		if json.Unmarshal(raw, &records) != nil || records == nil {
			return nil, fmt.Errorf("malformed harness state at %s: expected an object for %s entries", path, kind)
		}
		ids := make([]string, 0, len(records))
		for id := range records {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			var row map[string]any
			if json.Unmarshal(records[id], &row) != nil || row == nil || row["kind"] != any(kind) || row["id"] != any(id) {
				return nil, fmt.Errorf("malformed harness state at %s: invalid %s entry %s", path, kind, id)
			}
			if _, ok := row["title"].(string); !ok {
				return nil, fmt.Errorf("malformed harness state at %s: invalid %s entry %s", path, kind, id)
			}
			if _, ok := row["content"].(string); !ok {
				return nil, fmt.Errorf("malformed harness state at %s: invalid %s entry %s", path, kind, id)
			}
			row["scope"] = string(scope)
			rows = append(rows, row)
		}
	}
	return rows, nil
}
func (s *CliClientSettings) DeleteHarnessEntry(sessionFile *string, selected map[string]any) error {
	scope, _ := selected["scope"].(string)
	id, _ := selected["id"].(string)
	kind, _ := selected["kind"].(string)
	var dir string
	switch scope {
	case "global":
		dir = core.GetGlobalHarnessStateDir(s.AgentDir)
	case "local":
		if sessionFile == nil {
			return fmt.Errorf("A persisted session is required to delete a local entry")
		}
		artifact, e := sessionArtifactDirForLog(*sessionFile)
		if e != nil {
			return e
		}
		dir = core.GetLocalHarnessStateDir(artifact)
	case "group":
		if sessionFile == nil {
			return fmt.Errorf("A persisted session is required to delete a group entry")
		}
		artifact, e := sessionArtifactDirForLog(*sessionFile)
		if e != nil {
			return e
		}
		lookup, ok := core.GroupLookupForArtifactDir(s.AgentDir, artifact)
		if !ok {
			return fmt.Errorf("This session has no group")
		}
		group, ok := lookup.Resolve()
		if !ok {
			return fmt.Errorf("This session has no group")
		}
		dir = group.Dir
	default:
		return fmt.Errorf("Invalid scope for the selected harness entry")
	}
	path := core.GetHarnessStatePath(dir)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil {
		return fmt.Errorf("malformed harness state: %s", path)
	}
	var entries map[string]map[string]json.RawMessage
	if json.Unmarshal(doc["entries"], &entries) != nil {
		return fmt.Errorf("malformed harness state: %s", path)
	}
	snapshot := make(map[string]any, len(selected))
	for key, value := range selected {
		if key != "scope" && key != "group" {
			snapshot[key] = value
		}
	}
	selectedBytes, _ := json.Marshal(snapshot)
	row := entries[kind][id]
	var current map[string]any
	if len(row) == 0 || json.Unmarshal(row, &current) != nil {
		return fmt.Errorf("selected harness entry changed or was removed")
	}
	currentBytes, _ := json.Marshal(current)
	if !bytes.Equal(canonicalJSON(selectedBytes), canonicalJSON(currentBytes)) {
		return fmt.Errorf("selected harness entry changed or was removed")
	}
	delete(entries[kind], id)
	updatedEntries, _ := json.Marshal(entries)
	doc["entries"] = updatedEntries
	output, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err = os.WriteFile(tmp, output, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
func canonicalJSON(raw []byte) []byte {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	b, _ := json.Marshal(v)
	return b
}
func sessionArtifactDirForLog(sessionFile string) (string, error) {
	parent := filepath.Dir(sessionFile)
	if parent == "." || parent == string(os.PathSeparator) {
		return "", fmt.Errorf("Cannot locate the harness store for session %s", sessionFile)
	}
	base := strings.TrimSuffix(filepath.Base(sessionFile), filepath.Ext(sessionFile))
	return filepath.Join(filepath.Dir(parent), "session-artifacts", base), nil
}

func (s *CliClientSettings) WebSearchProvider() string {
	return string(s.manager().GetWebSearchProvider())
}
func (s *CliClientSettings) SetWebSearchProvider(provider string) error {
	switch core.WebSearchProvider(provider) {
	case core.WebSearchProviderSerper, core.WebSearchProviderEco, core.WebSearchProviderChatGPT, core.WebSearchProviderClaude, core.WebSearchProviderDeepSeek:
		return s.manager().SetWebSearchProvider(core.WebSearchProvider(provider))
	default:
		return fmt.Errorf("Invalid web search provider %q", provider)
	}
}
func (s *CliClientSettings) DefaultServiceTier() string {
	return string(s.manager().GetDefaultServiceTier())
}
func (s *CliClientSettings) SetDefaultServiceTier(tier string) error {
	switch tier {
	case "default", "auto", "flex", "priority":
		return s.manager().SetDefaultServiceTier(tier)
	default:
		return fmt.Errorf("Invalid service tier %q", tier)
	}
}
func (s *CliClientSettings) TelemetryStatus() string {
	return core.TelemetryStatusText(s.manager(), s.AgentDir)
}
func (s *CliClientSettings) SetTelemetryEnabledText(enabled bool) (string, error) {
	return core.SetTelemetryEnabledText(s.manager(), s.AgentDir, enabled)
}

func (s *CliClientSettings) GlobalModelChoices() (GlobalModelChoices, error) {
	policy := daemon.LoadModelAllowlist(s.Cwd, s.AgentDir)
	if policy.Kind == daemon.AllowlistUnreadable {
		return GlobalModelChoices{}, fmt.Errorf("%s", policy.Reason)
	}
	registry, err := core.NewModelRegistryFromAgentDir(s.AgentDir)
	if err != nil {
		return GlobalModelChoices{}, err
	}
	models := childChoices(registry.GetAll(), policy, nil)
	if policy.Kind == daemon.AllowlistPatterns {
		for _, rule := range policy.Values {
			if !strings.ContainsAny(rule, "*?[") && strings.Contains(rule, "/") {
				found := false
				for _, m := range models {
					if strings.EqualFold(m.Selector, rule) {
						found = true
						break
					}
				}
				if !found {
					models = append(models, ChildModelChoice{Selector: rule, Name: "Not in catalog", Allowed: true, Inherited: true})
				}
			}
		}
		sort.Slice(models, func(i, j int) bool { return models[i].Selector < models[j].Selector })
	}
	return GlobalModelChoices{Unrestricted: policy.Kind == daemon.AllowlistUnrestricted, Models: models}, nil
}
func (s *CliClientSettings) SetGlobalModels(models []string) error {
	return s.manager().SetAllowedModels(models)
}
func (s *CliClientSettings) ChildPolicy(sessionFile string) (ChildPolicy, error) {
	owner, err := subagentOwnerLog(sessionFile)
	if err != nil {
		return ChildPolicy{}, err
	}
	p, err := core.LoadSessionSubagentPolicy(owner)
	if err != nil {
		return ChildPolicy{}, err
	}
	global := daemon.LoadModelAllowlist(s.Cwd, s.AgentDir)
	var count *int
	if p.AllowedModels != nil {
		n := len(p.AllowedModels)
		count = &n
	}
	effort := types.ThinkingLevelFromStr(func() string {
		if p.Effort == nil {
			return ""
		}
		return string(*p.Effort)
	}())
	inherited := InheritedChildModels{Kind: map[daemon.DaemonAllowlistKind]string{daemon.AllowlistUnrestricted: "all", daemon.AllowlistUnreadable: "unreadable", daemon.AllowlistPatterns: "patterns", daemon.AllowlistSelected: "patterns"}[global.Kind]}
	if global.Kind == daemon.AllowlistPatterns || global.Kind == daemon.AllowlistSelected {
		inherited.PatternCount = len(global.Values)
	}
	return ChildPolicy{ModelRules: count, Inherited: inherited, Effort: effort}, nil
}
func (s *CliClientSettings) ChildModelChoices(sessionFile string) (ChildModelChoices, error) {
	owner, err := subagentOwnerLog(sessionFile)
	if err != nil {
		return ChildModelChoices{}, err
	}
	p, err := core.LoadSessionSubagentPolicy(owner)
	if err != nil {
		return ChildModelChoices{}, err
	}
	global := daemon.LoadModelAllowlist(s.Cwd, s.AgentDir)
	var override *daemon.DaemonAllowlist
	if p.AllowedModels != nil {
		v := daemon.SessionModelOverride(p.AllowedModels, p.ExactModelSelectors)
		override = &v
	}
	registry := core.NewFileModelRegistry(core.NewFileAuthStorage(s.AgentDir, nil), filepath.Join(s.AgentDir, "models.json"))
	choices := childChoices(registry.GetRlmSearchableModels(), global, override)
	summary, err := s.ChildPolicy(sessionFile)
	if err != nil {
		return ChildModelChoices{}, err
	}
	return ChildModelChoices{Policy: summary, Models: choices}, nil
}
func (s *CliClientSettings) SetChildModels(sessionFile string, models []string) error {
	owner, err := subagentOwnerLog(sessionFile)
	if err != nil {
		return err
	}
	return core.SetSessionSubagentModels(owner, models)
}
func (s *CliClientSettings) SetChildEffort(sessionFile string, effort *types.ModelThinkingLevel) error {
	owner, err := subagentOwnerLog(sessionFile)
	if err != nil {
		return err
	}
	return core.SetSessionSubagentEffort(owner, effort)
}
func childChoices(catalog []types.Model, global daemon.DaemonAllowlist, override *daemon.DaemonAllowlist) []ChildModelChoice {
	out := make([]ChildModelChoice, 0, len(catalog))
	for _, m := range catalog {
		selector := m.Provider + "/" + m.ID
		inherited := global.Allows(selector)
		allowed := inherited
		if override != nil {
			allowed = override.Allows(selector)
		}
		out = append(out, ChildModelChoice{Selector: selector, Name: m.Name, Allowed: allowed, Inherited: inherited})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Selector < out[j].Selector })
	dedup := out[:0]
	for _, m := range out {
		if len(dedup) == 0 || dedup[len(dedup)-1].Selector != m.Selector {
			dedup = append(dedup, m)
		}
	}
	return dedup
}
func subagentOwnerLog(sessionFile string) (string, error) {
	header, ok := core.ReadSessionHeaderMetadata(sessionFile)
	if !ok {
		return "", fmt.Errorf("Cannot read the attached session header")
	}
	return core.SessionSubagentPolicyOwnerLog(sessionFile, core.ResolveSessionRLMDepth(header))
}
