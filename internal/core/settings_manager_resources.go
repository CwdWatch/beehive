package core

import (
	"encoding/json"
	"fmt"

	"github.com/csmoke66/beehive/internal/types"
)

func (m *SettingsManager) SetPackages(packages []json.RawMessage) {
	value, err := rawJSONArray(packages)
	if err != nil {
		m.errors = append(m.errors, SettingsError{SettingsScopeGlobal, err.Error()})
		return
	}
	m.global.packages = append([]json.RawMessage{}, packages...)
	m.persistScopeField(SettingsScopeGlobal, "packages", value)
	m.refreshMerged()
}

func (m *SettingsManager) SetProjectPackages(packages []json.RawMessage) {
	value, err := rawJSONArray(packages)
	if err != nil {
		m.errors = append(m.errors, SettingsError{SettingsScopeProject, err.Error()})
		return
	}
	m.persistScopeField(SettingsScopeProject, "packages", value)
	if m.projectRaw == nil {
		document := types.NewOrderedObject()
		m.projectRaw = &document
	}
	m.projectRaw.Set("packages", value)
	m.refreshMerged()
}

func (m *SettingsManager) SetGlobalResourceArray(field string, values []string) {
	if values == nil {
		values = []string{}
	}
	value, err := json.Marshal(values)
	if err != nil {
		m.errors = append(m.errors, SettingsError{SettingsScopeGlobal, err.Error()})
		return
	}
	switch field {
	case "skills":
		m.global.skills = append([]string{}, values...)
	case "prompts":
		m.global.prompts = append([]string{}, values...)
	default:
		return
	}
	m.persistScopeField(SettingsScopeGlobal, field, value)
	m.refreshMerged()
}

func (m *SettingsManager) SetProjectResourceArray(field string, values []string) {
	if values == nil {
		values = []string{}
	}
	value, err := json.Marshal(values)
	if err != nil {
		m.errors = append(m.errors, SettingsError{SettingsScopeProject, err.Error()})
		return
	}
	switch field {
	case "skills":
		m.project.skills = append([]string{}, values...)
	case "prompts":
		m.project.prompts = append([]string{}, values...)
	default:
		return
	}
	m.persistScopeField(SettingsScopeProject, field, value)
	m.refreshMerged()
}

func rawJSONArray(values []json.RawMessage) (json.RawMessage, error) {
	for _, value := range values {
		if !json.Valid(value) {
			return nil, fmt.Errorf("invalid package JSON value %q", value)
		}
	}
	if values == nil {
		values = []json.RawMessage{}
	}
	return json.Marshal(values)
}
