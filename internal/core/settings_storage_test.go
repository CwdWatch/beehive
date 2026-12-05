package core

import "testing"

func TestInMemorySettingsStorageNilUpdatePreservesDocument(t *testing.T) {
	storage := &InMemorySettingsStorage{}
	content := `{"telemetry":{"unknown":1}}`
	if err := storage.WithLock(SettingsScopeGlobal, func(*string) *string { return &content }); err != nil {
		t.Fatal(err)
	}
	if err := storage.WithLock(SettingsScopeGlobal, func(*string) *string { return nil }); err != nil {
		t.Fatal(err)
	}
	got, err := storage.Read(SettingsScopeGlobal)
	if err != nil || got == nil || *got != content {
		t.Fatalf("nil update changed document: got=%v err=%v", got, err)
	}
}
