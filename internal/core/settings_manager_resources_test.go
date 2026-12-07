package core

import (
	"encoding/json"
	"reflect"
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

func TestProjectResourceWritePreservesOtherFields(t *testing.T) {
	manager, storage := newInteractiveSettings(t,
		`{"prompts":["global"],"defaultProvider":"global"}`,
		`{"prompts":["project"],"defaultProvider":"project","queueMode":"all"}`)
	if got := manager.GetDefaultProvider(); got == nil || *got != "project" {
		t.Fatalf("project provider precedence = %v", got)
	}
	manager.SetProjectResourceArray("prompts", []string{"updated"})
	raw, err := storage.Read(SettingsScopeProject)
	if err != nil || raw == nil {
		t.Fatalf("read project settings: %v", err)
	}
	var got, want any
	if err := json.Unmarshal([]byte(*raw), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"prompts":["updated"],"defaultProvider":"project","queueMode":"all"}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("project settings = %s, want %v", *raw, want)
	}
	if got := manager.Reopen().Settings().prompts; len(got) != 1 || got[0] != "updated" {
		t.Fatalf("reopened prompts = %v", got)
	}
}
