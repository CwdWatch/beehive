package core

import (
	"os"
	"path/filepath"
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
