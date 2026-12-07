package core

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

const RecentModelsLimit = 20
const DefaultIdleEvictionMinutes uint64 = 90

type SettingsError struct {
	Scope   SettingsScope
	Message string
}
type SettingsManager struct {
	storage                                   SettingsStorage
	global, project, merged, runtimeOverrides Settings
	globalRaw, projectRaw                     *types.OrderedObject
	globalLoadError, projectLoadError         error
	pendingGlobalFields                       map[string]struct{}
	errors                                    []SettingsError
}

func NewSettingsManager(storage SettingsStorage) *SettingsManager {
	m := &SettingsManager{storage: storage}
	_ = m.Reload()
	return m
}

func CreateSettingsManager(cwd, agentDir string) *SettingsManager {
	return NewSettingsManager(NewFileSettingsStorage(cwd, agentDir))
}

func NewInMemorySettingsManager(initial Settings) *SettingsManager {
	storage := &InMemorySettingsStorage{}
	content := ""
	if data, err := json.MarshalIndent(initial, "", "  "); err == nil {
		content = string(data)
	}
	_ = storage.WithLock(SettingsScopeGlobal, func(*string) *string { return &content })
	return NewSettingsManager(storage)
}

// Reopen returns a fresh view of the same store while preserving runtime overrides.
func (m *SettingsManager) Reopen() *SettingsManager {
	fresh := NewSettingsManager(m.storage)
	fresh.ApplyOverrides(m.runtimeOverrides)
	return fresh
}
func (m *SettingsManager) Reload() error {
	var loaded [2]Settings
	var rawDocuments [2]*types.OrderedObject
	loadErrors := [2]error{}
	for i, scope := range []SettingsScope{SettingsScopeGlobal, SettingsScopeProject} {
		raw, err := m.storage.Read(scope)
		if err != nil {
			loadErrors[i] = err
			m.errors = append(m.errors, SettingsError{scope, err.Error()})
			continue
		}
		if raw != nil {
			settings, document, err := migrateAndLoadSettings(*raw)
			if err != nil {
				loadErrors[i] = err
				m.errors = append(m.errors, SettingsError{scope, err.Error()})
				continue
			}
			loaded[i], rawDocuments[i] = settings, document
		}
		if scope == SettingsScopeProject {
			loaded[i].sessionDir = nil
			loaded[i].shellPath = nil
			loaded[i].shellCommandPrefix = nil
			loaded[i].npmCommand = nil
			loaded[i].packages = nil
			loaded[i].mcpServers = nil
			loaded[i].mcpCatalogSources = nil
		}
	}
	m.global, m.project = loaded[0], loaded[1]
	m.pendingGlobalFields = nil
	m.globalRaw, m.projectRaw = rawDocuments[0], rawDocuments[1]
	m.globalLoadError, m.projectLoadError = loadErrors[0], loadErrors[1]
	m.merged = DeepMerge(m.global, m.project)
	m.merged = DeepMerge(m.merged, m.runtimeOverrides)
	return nil
}
func (m *SettingsManager) Settings() Settings        { return m.merged }
func (m *SettingsManager) GlobalSettings() Settings  { return m.global }
func (m *SettingsManager) ProjectSettings() Settings { return m.project }
func (m *SettingsManager) DrainErrors() []SettingsError {
	errors := m.errors
	m.errors = nil
	return errors
}

func (m *SettingsManager) refreshMerged() {
	m.merged = DeepMerge(m.global, m.project)
	m.merged = DeepMerge(m.merged, m.runtimeOverrides)
}

// BranchSummarySettings returns the merged settings for branch-summary generation.
func (m *SettingsManager) BranchSummarySettings() BranchSummarySettings {
	if m.merged.branchSummary == nil {
		return BranchSummarySettings{}
	}
	return *m.merged.branchSummary
}
func (m *SettingsManager) Errors() []SettingsError { return append([]SettingsError(nil), m.errors...) }
func (m *SettingsManager) ApplyOverrides(s Settings) {
	m.runtimeOverrides = DeepMerge(m.runtimeOverrides, s)
	m.merged = DeepMerge(m.merged, s)
}
func (m *SettingsManager) save(before Settings, fields ...string) error {
	pendingFields := make(map[string]struct{}, len(m.pendingGlobalFields)+len(fields))
	for field := range m.pendingGlobalFields {
		pendingFields[field] = struct{}{}
	}
	for _, field := range fields {
		pendingFields[field] = struct{}{}
	}
	pending := make([]string, 0, len(pendingFields))
	for field := range pendingFields {
		pending = append(pending, field)
	}
	sort.Strings(pending)
	if err := m.persistGlobalFields(pending); err != nil {
		m.global = before
		m.refreshMerged()
		return err
	}
	m.refreshMerged()
	if m.globalLoadError == nil {
		m.pendingGlobalFields = nil
	}
	return nil
}
func (m *SettingsManager) SetDefaultProvider(v string) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.defaultProvider = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "defaultProvider")
}
func (m *SettingsManager) SetDefaultModelAndProvider(provider, model string) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.defaultProvider = &provider
	m.global.defaultModel = &model
	recent := []string{provider + "/" + model}
	for _, v := range m.global.recentModels {
		if v != recent[0] && len(recent) < RecentModelsLimit {
			recent = append(recent, v)
		}
	}
	m.global.recentModels = recent
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "defaultProvider", "defaultModel", "recentModels")
}
func (m *SettingsManager) GetChatDetail() string {
	if m.merged.chatDetail != nil && (*m.merged.chatDetail == "details" || *m.merged.chatDetail == "all") {
		return *m.merged.chatDetail
	}
	return "overview"
}
func (m *SettingsManager) SetChatDetail(v string) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.chatDetail = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "chatDetail")
}
func (m *SettingsManager) GetHarnessRefinements() bool {
	return m.global.harnessRefinements == nil || *m.global.harnessRefinements
}
func (m *SettingsManager) SetHarnessRefinements(v bool) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.harnessRefinements = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "harnessRefinements")
}
func (m *SettingsManager) String() string {
	return fmt.Sprintf("SettingsManager(%d errors)", len(m.errors))
}

func (m *SettingsManager) GetDefaultProvider() *string { return m.merged.defaultProvider }
func (m *SettingsManager) GetDefaultModel() *string    { return m.merged.defaultModel }
func (m *SettingsManager) GetAuxiliaryModel() *string  { return m.merged.auxiliaryModel }
func (m *SettingsManager) GetImageModel() *string {
	if m.merged.imageModel == nil {
		return nil
	}
	value := strings.TrimSpace(*m.merged.imageModel)
	if value == "" {
		return nil
	}
	return &value
}
func (m *SettingsManager) GetAllowedModels() []string {
	if m.global.allowedModels == nil {
		return nil
	}
	var patterns []string
	for _, pattern := range *m.global.allowedModels {
		if pattern = strings.TrimSpace(pattern); pattern != "" {
			patterns = append(patterns, pattern)
		}
	}
	return patterns
}
func (m *SettingsManager) GetRecentModels() []string {
	return append([]string{}, m.merged.recentModels...)
}
func (m *SettingsManager) RecordModelUse(provider, model string) {
	name := provider + "/" + model
	recent := []string{name}
	for _, value := range m.global.recentModels {
		if value != name && len(recent) < RecentModelsLimit {
			recent = append(recent, value)
		}
	}
	m.global.recentModels = recent
	if m.pendingGlobalFields == nil {
		m.pendingGlobalFields = make(map[string]struct{})
	}
	m.pendingGlobalFields["recentModels"] = struct{}{}
	m.refreshMerged()
}
func (m *SettingsManager) SetDefaultServiceTier(tier string) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.defaultServiceTier = &tier
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "defaultServiceTier")
}
func (m *SettingsManager) SetRetryEnabled(enabled bool) error {
	before := DeepMerge(Settings{}, m.global)
	if m.global.retry == nil {
		m.global.retry = &RetrySettings{}
	}
	m.global.retry.Enabled = &enabled
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "retry.enabled")
}
func (m *SettingsManager) GetSteeringMode() QueueModeSetting {
	if m.merged.steeringMode != nil {
		return *m.merged.steeringMode
	}
	return QueueModeAll
}
func (m *SettingsManager) GetFollowUpMode() QueueModeSetting {
	if m.merged.followUpMode != nil {
		return *m.merged.followUpMode
	}
	return QueueModeOneAtATime
}
func (m *SettingsManager) GetDefaultThinkingLevel() *ThinkingLevelSetting {
	return m.merged.defaultThinkingLevel
}
