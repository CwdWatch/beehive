package core

import (
	"bytes"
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
	if err := json.Unmarshal(value, &m.global.packages); err != nil {
		m.errors = append(m.errors, SettingsError{SettingsScopeGlobal, err.Error()})
		return
	}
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
	normalized := make([]json.RawMessage, 0, len(values))
	for _, value := range values {
		if !json.Valid(value) {
			return nil, fmt.Errorf("invalid package JSON value %q", value)
		}
		if err := types.ValidateSerdeJSONNumbers(value); err != nil {
			return nil, err
		}
		item, err := types.NormalizeSerdeJSONValue(bytes.TrimSpace(value))
		if err != nil {
			return nil, err
		}
		normalized = append(normalized, item)
	}
	return json.Marshal(normalized)
}
