package core

import (
	"encoding/json"
	"testing"
)

func TestResourceArraysPersistEmptyInsteadOfNull(t *testing.T) {
	storage := &InMemorySettingsStorage{}
	manager := NewSettingsManager(storage)
	manager.SetGlobalResourceArray("skills", nil)
	manager.SetProjectResourceArray("prompts", nil)
	for _, tc := range []struct {
		scope SettingsScope
		field string
	}{
		{SettingsScopeGlobal, "skills"}, {SettingsScopeProject, "prompts"},
	} {
		raw, err := storage.Read(tc.scope)
		if err != nil || raw == nil {
			t.Fatalf("read %s: %v", tc.field, err)
		}
		var document map[string]json.RawMessage
		if err := json.Unmarshal([]byte(*raw), &document); err != nil {
			t.Fatal(err)
		}
		if string(document[tc.field]) != "[]" {
			t.Errorf("%s = %s, want []", tc.field, document[tc.field])
		}
	}
}
