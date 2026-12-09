package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

func (m *SettingsManager) GlobalRaw() json.RawMessage {
	if m.globalRaw == nil {
		return nil
	}
	raw, _ := json.Marshal(m.globalRaw)
	return raw
}

func (m *SettingsManager) ProjectPackagesForRemoval() []json.RawMessage {
	if m.projectRaw == nil {
		return []json.RawMessage{}
	}
	var packages []json.RawMessage
	if raw, ok := m.projectRaw.Values["packages"]; !ok || json.Unmarshal(raw, &packages) != nil || packages == nil {
		return []json.RawMessage{}
	}
	for i, value := range packages {
		var compact bytes.Buffer
		if json.Compact(&compact, value) == nil {
			packages[i] = append(json.RawMessage(nil), compact.Bytes()...)
		}
	}
	return packages
}

func (m *SettingsManager) persistGlobalFields(fields []string) error {
	if m.globalLoadError != nil {
		err := fmt.Errorf("Global settings not saved: settings file failed to load: %w", m.globalLoadError)
		m.errors = append(m.errors, SettingsError{SettingsScopeGlobal, err.Error()})
		return err
	}
	if len(fields) == 0 {
		return nil
	}
	snapshotJSON, err := json.Marshal(m.global)
	if err != nil {
		return err
	}
	var snapshot types.OrderedObject
	if err := json.Unmarshal(snapshotJSON, &snapshot); err != nil {
		return err
	}
	var failure error
	var saved *types.OrderedObject
	err = m.storage.WithLock(SettingsScopeGlobal, func(current *string) *string {
		document, err := settingsObject(current)
		if err != nil {
			failure = err
			return nil
		}
		migrateSettingsDocument(&document)
		for _, field := range fields {
			if err := updateSettingsField(&document, snapshot, field); err != nil {
				failure = err
				return nil
			}
		}
		data, err := json.MarshalIndent(document, "", "  ")
		if err != nil {
			failure = err
			return nil
		}
		content := settingsJSONUnescapeSerde(data)
		saved = &document
		return &content
	})
	if err != nil {
		return err
	}
	if failure != nil {
		return failure
	}
	m.globalRaw = saved
	return nil
}

func (m *SettingsManager) persistScopeField(scope SettingsScope, field string, value json.RawMessage) {
	loadErr := m.globalLoadError
	if scope == SettingsScopeProject {
		loadErr = m.projectLoadError
	}
	if loadErr != nil {
		label := "Global"
		if scope == SettingsScopeProject {
			label = "Project"
		}
		m.errors = append(m.errors, SettingsError{scope, fmt.Sprintf("%s settings not saved: settings file failed to load: %s", label, loadErr)})
		return
	}
	var failure error
	err := m.storage.WithLock(scope, func(current *string) *string {
		document, err := settingsObject(current)
		if err != nil {
			failure = err
			return nil
		}
		document.Set(field, value)
		data, err := json.MarshalIndent(document, "", "  ")
		if err != nil {
			failure = err
			return nil
		}
		content := settingsJSONUnescapeSerde(data)
		return &content
	})
	if err != nil {
		failure = err
	}
	if failure != nil {
		m.errors = append(m.errors, SettingsError{scope, failure.Error()})
		return
	}
}

// Go escapes HTML characters and Unicode separators; serde_json writes them literally.
func settingsJSONUnescapeSerde(data []byte) string {
	var result strings.Builder
	for i := 0; i < len(data); i++ {
		if data[i] == '\\' && i+1 < len(data) {
			if i+6 <= len(data) {
				switch string(data[i : i+6]) {
				case `\u003c`:
					result.WriteByte('<')
					i += 5
					continue
				case `\u003e`:
					result.WriteByte('>')
					i += 5
					continue
				case `\u0026`:
					result.WriteByte('&')
					i += 5
					continue
				case `\u2028`:
					result.WriteRune('\u2028')
					i += 5
					continue
				case `\u2029`:
					result.WriteRune('\u2029')
					i += 5
					continue
				}
			}
			result.WriteByte(data[i])
			i++
		}
		result.WriteByte(data[i])
	}
	return result.String()
}

func settingsObject(current *string) (types.OrderedObject, error) {
	document := types.NewOrderedObject()
	if current == nil {
		return document, nil
	}
	// Validate every value before duplicate keys are collapsed, as serde_json::Value does.
	var value any
	if err := json.Unmarshal([]byte(*current), &value); err != nil {
		return types.OrderedObject{}, fmt.Errorf("parsing settings.json; settings not saved: %w", err)
	}
	if err := json.Unmarshal([]byte(*current), &document); err != nil {
		return types.OrderedObject{}, fmt.Errorf("parsing settings.json; settings not saved: %w", err)
	}
	// Drop the retired setting whenever a settings document is rewritten.
	swapRemoveSettingsField(&document, "telemetry")
	for _, key := range document.Keys {
		value, err := types.NormalizeSerdeJSONValue(document.Values[key])
		if err != nil {
			return types.OrderedObject{}, fmt.Errorf("parsing settings.json; settings not saved: %w", err)
		}
		document.Values[key] = value
	}
	return document, nil
}

func updateSettingsField(document *types.OrderedObject, snapshot types.OrderedObject, field string) error {
	parent, child, nested := strings.Cut(field, ".")
	if !nested {
		value, ok := snapshot.Values[field]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			swapRemoveSettingsField(document, field)
			return nil
		}
		document.Set(field, value)
		return nil
	}
	var target types.OrderedObject
	if current, ok := document.Values[parent]; ok {
		if err := json.Unmarshal(current, &target); err != nil {
			target = types.NewOrderedObject()
		}
	} else {
		target = types.NewOrderedObject()
	}
	var source types.OrderedObject
	if raw, ok := snapshot.Values[parent]; ok {
		if err := json.Unmarshal(raw, &source); err != nil {
			return err
		}
	}
	if value, ok := source.Values[child]; ok && !bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		target.Set(child, value)
	} else {
		swapRemoveSettingsField(&target, child)
	}
	encoded, err := json.Marshal(target)
	if err != nil {
		return err
	}
	document.Set(parent, encoded)
	return nil
}
