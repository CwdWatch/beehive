package core

import (
	"encoding/json"
	"testing"
)

func settingsWithJSON(t *testing.T, global, project string) *SettingsManager {
	t.Helper()
	storage := &InMemorySettingsStorage{}
	_ = storage.WithLock(SettingsScopeGlobal, func(*string) *string { return &global })
	_ = storage.WithLock(SettingsScopeProject, func(*string) *string { return &project })
	return NewSettingsManager(storage)
}
func TestToggleResourcePersistsTopLevelOverride(t *testing.T) {
	settings := settingsWithJSON(t, `{"skills":[]}`, `{}`)
	item := ResourceItem{Path: "/agent/skills/demo/SKILL.md", Metadata: PathMetadata{Scope: ScopeUser, Origin: TopLevelOrigin, Source: AutoResourceSource}, ResourceType: SkillsResource}
	written, err := ToggleResource(settings, "/work", "/agent", item, false)
	if err != nil {
		t.Fatal(err)
	}
	if written != "-skills/demo/SKILL.md" {
		t.Fatalf("pattern=%q", written)
	}
	if got := settings.global.skills; len(got) != 1 || got[0] != written {
		t.Fatalf("skills=%v", got)
	}
}
func TestToggleResourceAddsPackageFilter(t *testing.T) {
	settings := settingsWithJSON(t, `{"packages":["npm:demo"]}`, `{}`)
	item := ResourceItem{Path: "/pkg/skills/demo/SKILL.md", Metadata: PathMetadata{Scope: ScopeUser, Origin: PackageOrigin, Source: PackageResourceSource("npm:demo"), BaseDir: "/pkg"}, ResourceType: SkillsResource}
	written, err := ToggleResource(settings, "/work", "/agent", item, false)
	if err != nil {
		t.Fatal(err)
	}
	entries := settings.global.packages
	var obj map[string]json.RawMessage
	if len(entries) != 1 || json.Unmarshal(entries[0], &obj) != nil {
		t.Fatalf("packages=%s", entries)
	}
	var patterns []string
	if err = json.Unmarshal(obj["skills"], &patterns); err != nil {
		t.Fatal(err)
	}
	if len(patterns) != 1 || patterns[0] != written || written != "-skills/demo/SKILL.md" {
		t.Fatalf("patterns=%v written=%q", patterns, written)
	}
}

func TestTogglePackageStringMigrationPreservesSourceFirst(t *testing.T) {
	settings := settingsWithJSON(t, `{"packages":["./local-package"]}`, `{}`)
	item := ResourceItem{Path: "/pkg/skills/demo/SKILL.md", Metadata: PathMetadata{Scope: ScopeUser, Origin: PackageOrigin, Source: PackageResourceSource("./local-package"), BaseDir: "/pkg"}, ResourceType: SkillsResource}
	if _, err := ToggleResource(settings, "/work", "/agent", item, false); err != nil {
		t.Fatal(err)
	}
	got := string(settings.global.packages[0])
	want := `{"source":"./local-package","skills":["-skills/demo/SKILL.md"]}`
	if got != want {
		t.Fatalf("migrated package = %s, want %s", got, want)
	}
}

func TestToggleResourceWritesSerdeUnicodeSeparators(t *testing.T) {
	settings := settingsWithJSON(t, `{"future":"\u2028\u2029 \\u2028 \\u2029","skills":[]}`, `{}`)
	item := ResourceItem{Path: "/agent/skills/a\u2028b\u2029/SKILL.md", Metadata: PathMetadata{Scope: ScopeUser, Origin: TopLevelOrigin, Source: AutoResourceSource}, ResourceType: SkillsResource}
	if _, err := ToggleResource(settings, "/work", "/agent", item, false); err != nil {
		t.Fatal(err)
	}
	got, err := settings.storage.Read(SettingsScopeGlobal)
	if err != nil || got == nil {
		t.Fatalf("read settings: %v", err)
	}
	want := "{\n  \"future\": \"\u2028\u2029 \\\\u2028 \\\\u2029\",\n  \"skills\": [\n    \"-skills/a\u2028b\u2029/SKILL.md\"\n  ]\n}"
	if *got != want {
		t.Fatalf("settings = %q, want %q", *got, want)
	}
}

func TestTogglePackagePreservesOrderedUnrelatedSettings(t *testing.T) {
	settings := settingsWithJSON(t, `{"z":{"second":"<keep>&","first":[3,2]},"packages":[{"source":"npm:demo","extra":{"b":1,"a":2},"skills":["+skills/demo/SKILL.md","other"]}],"a":true}`, `{}`)
	item := ResourceItem{Path: "/pkg/skills/demo/SKILL.md", Metadata: PathMetadata{Scope: ScopeUser, Origin: PackageOrigin, Source: PackageResourceSource("npm:demo"), BaseDir: "/pkg"}, ResourceType: SkillsResource}
	if _, err := ToggleResource(settings, "/work", "/agent", item, false); err != nil {
		t.Fatal(err)
	}
	got, err := settings.storage.Read(SettingsScopeGlobal)
	if err != nil || got == nil {
		t.Fatalf("read settings: %v", err)
	}
	want := `{
  "z": {
    "second": "<keep>&",
    "first": [
      3,
      2
    ]
  },
  "packages": [
    {
      "source": "npm:demo",
      "extra": {
        "b": 1,
        "a": 2
      },
      "skills": [
        "other",
        "-skills/demo/SKILL.md"
      ]
    }
  ],
  "a": true
}`
	if *got != want {
		t.Fatalf("settings = %s, want %s", *got, want)
	}
}
