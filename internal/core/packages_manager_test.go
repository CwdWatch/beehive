package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPackageManagerWebsearchCredentialGate(t *testing.T) {
	agentDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(agentDir, "auth.json"), []byte(`{"serper":{"type":"api_key","key":"stored"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if !websearchEnabledByCredential(agentDir, WebSearchProviderSerper, nil) {
		t.Fatal("stored provider credential should enable websearch")
	}
	if websearchEnabledByCredential(agentDir, WebSearchProviderEco, nil) {
		t.Fatal("credential for a different provider should not enable websearch")
	}
	ambient := " ambient-key "
	if !websearchEnabledByCredential(agentDir, WebSearchProviderEco, &ambient) {
		t.Fatal("ambient selected-provider key should enable websearch")
	}
	settings := NewInMemorySettingsManager(Settings{})
	disabled := false
	settings.ApplyOverrides(Settings{bundledSkills: &BundledSkillsSettings{Websearch: &disabled}})
	manager := NewPackageManagerWithOptions(PackageManagerOptions{AgentDir: agentDir, Settings: settings})
	if manager.BundledWebsearchEnabled() {
		t.Fatal("explicit false should override available credentials")
	}
}

func TestPackageManagerPackageIdentityUsesInputCWD(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "work")
	agent := filepath.Join(root, "agent")
	if err := os.MkdirAll(filepath.Join(cwd, "pkg"), 0700); err != nil {
		t.Fatal(err)
	}
	manager := NewPackageManagerWithOptions(PackageManagerOptions{CWD: cwd, AgentDir: agent, Settings: NewInMemorySettingsManager(Settings{})})
	added, err := manager.AddSourceToSettings("./pkg", User)
	if err != nil || !added {
		t.Fatalf("add: %v %v", added, err)
	}
	added, err = manager.AddSourceToSettings(filepath.Join(cwd, "pkg"), User)
	if err != nil || added {
		t.Fatalf("duplicate add: %v %v", added, err)
	}
	removed, err := manager.RemoveSourceFromSettings(filepath.Join(cwd, "pkg"), User)
	if err != nil || !removed {
		t.Fatalf("remove: %v %v", removed, err)
	}
}

func TestPackageManagerProgressIncludesOperationMessage(t *testing.T) {
	manager := NewPackageManagerWithOptions(PackageManagerOptions{CWD: t.TempDir(), AgentDir: t.TempDir(), Settings: NewInMemorySettingsManager(Settings{})})
	var events []ProgressEvent
	manager.SetProgressCallback(func(event ProgressEvent) { events = append(events, event) })
	err := manager.Install("./missing", User)
	if err == nil || len(events) != 2 || events[0].Kind != ProgressStart || events[0].Message == nil || *events[0].Message != "Installing ./missing..." || events[1].Kind != ProgressError {
		t.Fatalf("events=%#v err=%v", events, err)
	}
}

func TestPackageSettingsWriteMigratesLegacyFields(t *testing.T) {
	for _, scope := range []UserOrProject{User, Project} {
		t.Run(string(scope), func(t *testing.T) {
			settings, storage := newInteractiveSettings(t, `{"queueMode":"all"}`, `{"queueMode":"all"}`)
			manager := NewPackageManager(t.TempDir(), t.TempDir(), settings)
			if added, err := manager.AddSourceToSettings("npm:example", scope); err != nil || !added {
				t.Fatalf("add: added=%v err=%v", added, err)
			}
			target := SettingsScopeGlobal
			if scope == Project {
				target = SettingsScopeProject
			}
			raw, err := storage.Read(target)
			if err != nil || raw == nil {
				t.Fatalf("read: %v %v", raw, err)
			}
			var got map[string]json.RawMessage
			if err := json.Unmarshal([]byte(*raw), &got); err != nil {
				t.Fatal(err)
			}
			if _, ok := got["queueMode"]; ok || string(got["steeringMode"]) != `"all"` {
				t.Fatalf("legacy field not migrated: %s", *raw)
			}
		})
	}
}

type failingPackageSettingsStorage struct {
	*InMemorySettingsStorage
}

func (s *failingPackageSettingsStorage) WithLock(scope SettingsScope, update func(*string) *string) error {
	old, err := s.Read(scope)
	if err != nil {
		return err
	}
	update(old)
	return errors.New("synthetic write failure")
}

func TestPackageSettingsWriteFailureKeepsScopeUnchanged(t *testing.T) {
	for _, scope := range []UserOrProject{User, Project} {
		for _, remove := range []bool{false, true} {
			t.Run(string(scope)+fmt.Sprint("/remove=", remove), func(t *testing.T) {
				storage := &InMemorySettingsStorage{}
				initial := `{"packages":["npm:existing"]}`
				target := SettingsScopeGlobal
				if scope == Project {
					target = SettingsScopeProject
				}
				if err := storage.WithLock(target, func(*string) *string { return &initial }); err != nil {
					t.Fatal(err)
				}
				settings := NewSettingsManager(&failingPackageSettingsStorage{storage})
				manager := NewPackageManager(t.TempDir(), t.TempDir(), settings)
				beforeGlobal, beforeProject := settings.global, settings.project
				beforePackages := manager.PackagesForScope(scope)
				var err error
				if remove {
					_, err = manager.RemoveSourceFromSettings("npm:existing", scope)
				} else {
					_, err = manager.AddSourceToSettings("npm:new", scope)
				}
				if err == nil {
					t.Fatal("expected write failure")
				}
				if !reflect.DeepEqual(beforeGlobal, settings.global) || !reflect.DeepEqual(beforeProject, settings.project) || !reflect.DeepEqual(beforePackages, manager.PackagesForScope(scope)) {
					t.Fatal("failed write changed in-memory package settings")
				}
			})
		}
	}
}
