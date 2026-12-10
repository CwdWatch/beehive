package core

import (
	"testing"
)

func settingsWithJSON(t *testing.T, global, project string) *SettingsManager {
	t.Helper()
	storage := &InMemorySettingsStorage{}
	_ = storage.WithLock(SettingsScopeGlobal, func(*string) *string { return &global })
	_ = storage.WithLock(SettingsScopeProject, func(*string) *string { return &project })
	return NewSettingsManager(storage)
}
