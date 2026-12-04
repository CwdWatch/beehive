package core

import (
	"encoding/json"
	"fmt"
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
	errors                                    []SettingsError
}

func NewSettingsManager(storage SettingsStorage) *SettingsManager {
	m := &SettingsManager{storage: storage}
	_ = m.Reload()
	return m
}
func (m *SettingsManager) Reload() error {
	var loaded [2]Settings
	for i, scope := range []SettingsScope{SettingsScopeGlobal, SettingsScopeProject} {
		raw, e := m.storage.Read(scope)
		if e != nil {
			m.errors = append(m.errors, SettingsError{scope, e.Error()})
			continue
		}
		if raw != nil {
			loaded[i] = FromValueLenient(json.RawMessage(*raw))
		}
	}
	m.global, m.project = loaded[0], loaded[1]
	m.merged = DeepMerge(m.global, m.project)
	m.merged = DeepMerge(m.merged, m.runtimeOverrides)
	return nil
}
func (m *SettingsManager) Settings() Settings       { return m.merged }
func (m *SettingsManager) GlobalSettings() Settings { return m.global }
func (m *SettingsManager) Errors() []SettingsError  { return append([]SettingsError(nil), m.errors...) }
func (m *SettingsManager) ApplyOverrides(s Settings) {
	m.runtimeOverrides = DeepMerge(m.runtimeOverrides, s)
	m.merged = DeepMerge(m.merged, s)
}
func (m *SettingsManager) save(fields ...string) error {
	data, e := json.MarshalIndent(m.global, "", "  ")
	if e != nil {
		return e
	}
	content := string(data)
	return m.storage.WithLock(SettingsScopeGlobal, func(*string) *string { return &content })
}
func (m *SettingsManager) SetDefaultProvider(v string) error {
	m.global.defaultProvider = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("defaultProvider")
}
func (m *SettingsManager) SetDefaultModelAndProvider(provider, model string) error {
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
	return m.save("defaultProvider", "defaultModel", "recentModels")
}
func (m *SettingsManager) GetChatDetail() string {
	if m.merged.chatDetail != nil && (*m.merged.chatDetail == "details" || *m.merged.chatDetail == "all") {
		return *m.merged.chatDetail
	}
	return "overview"
}
func (m *SettingsManager) SetChatDetail(v string) error {
	m.global.chatDetail = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("chatDetail")
}
func (m *SettingsManager) GetHarnessRefinements() bool {
	return m.merged.harnessRefinements == nil || *m.merged.harnessRefinements
}
func (m *SettingsManager) SetHarnessRefinements(v bool) error {
	m.global.harnessRefinements = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("harnessRefinements")
}
func (m *SettingsManager) String() string {
	return fmt.Sprintf("SettingsManager(%d errors)", len(m.errors))
}
