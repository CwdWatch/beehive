package core

import (
	"reflect"
	"testing"
)

func TestModelPreferenceScopes(t *testing.T) {
	settings, _ := newInteractiveSettings(t, `{"allowedModels":["  global/model  ", " ", "other/*"],"recentModels":["global/model"]}`, `{"allowedModels":["project/model"],"recentModels":["project/model"]}`)
	if got, want := settings.GetAllowedModels(), []string{"global/model", "other/*"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("allowed models = %#v, want %#v", got, want)
	}
	if got, want := settings.GetRecentModels(), []string{"project/model"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("recent models = %#v, want %#v", got, want)
	}
	settings, _ = newInteractiveSettings(t, `{"allowedModels":[" ", ""]}`, `{"allowedModels":["project/model"]}`)
	if got := settings.GetAllowedModels(); got != nil {
		t.Fatalf("blank global allowlist = %#v, want unrestricted", got)
	}
}

func TestRecordModelUsePersistsWithNextSettingsChange(t *testing.T) {
	settings, _ := newInteractiveSettings(t, `{"recentModels":["old/model"]}`, `{}`)
	settings.RecordModelUse("new", "model")
	if err := settings.SetDefaultProvider("new"); err != nil {
		t.Fatal(err)
	}
	if got, want := settings.Reopen().GetRecentModels(), []string{"new/model", "old/model"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("reopened recent models = %#v, want %#v", got, want)
	}
}
