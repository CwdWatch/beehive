package core

import (
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestProjectSettingsMergePreservesNestedObjectOrder(t *testing.T) {
	manager, _ := newInteractiveSettings(t, `{"futureSetting":{"z":1,"a":2}}`, `{"futureSetting":{"z":3,"m":4}}`)
	got := string(manager.Settings().Extra["futureSetting"])
	if got != `{"z":3,"a":2,"m":4}` {
		t.Fatalf("merged object = %s, want insertion order preserved", got)
	}
}

func TestProjectSettingsMergePreservesNullInReplacementObjects(t *testing.T) {
	manager, _ := newInteractiveSettings(t, `{"futureSetting": "old"}`, `{"futureSetting": {"nested": null}}`)
	got := string(manager.Settings().Extra["futureSetting"])
	if got != `{"nested":null}` {
		t.Fatalf("replacement object = %s, want nested null retained", got)
	}
}

func TestRetryMigrationPreservesRustWritebackOrder(t *testing.T) {
	manager, storage := newInteractiveSettings(t, `{"retry":{"maxDelayMs":500,"first":1,"last":2}}`, `{}`)
	if err := manager.SetTransport(TransportSSE); err != nil {
		t.Fatal(err)
	}
	got, err := storage.Read(SettingsScopeGlobal)
	if err != nil || got == nil {
		t.Fatalf("read settings: %v", err)
	}
	want := `{
  "retry": {
    "last": 2,
    "first": 1,
    "provider": {
      "maxRetryDelayMs": 500
    }
  },
  "transport": "sse"
}`
	if *got != want {
		t.Fatalf("settings writeback = %s, want %s", *got, want)
	}
}

func TestSettingsMigrationPreservesRustWritebackOrder(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
	}{
		{"websockets", `{"websockets":true,"a":1,"b":2}`, "{\n  \"b\": 2,\n  \"a\": 1,\n  \"transport\": \"websocket\",\n  \"defaultProvider\": \"probe\"\n}"},
		{"telemetry", `{"telemetry":"bad","a":1,"b":2}`, "{\n  \"b\": 2,\n  \"a\": 1,\n  \"defaultProvider\": \"probe\"\n}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, storage := newInteractiveSettings(t, tc.input, `{}`)
			if err := manager.SetDefaultProvider("probe"); err != nil {
				t.Fatal(err)
			}
			got, err := storage.Read(SettingsScopeGlobal)
			if err != nil || got == nil {
				t.Fatalf("read settings: %v", err)
			}
			if *got != tc.want {
				t.Fatalf("settings writeback = %s, want %s", *got, tc.want)
			}
		})
	}
}

func TestWebSocketTransportMatchesRustStorage(t *testing.T) {
	manager, storage := newInteractiveSettings(t, `{"transport":"web-socket"}`, `{}`)
	if got := manager.GetTransport(); got != TransportWebSocket {
		t.Errorf("loaded transport = %q, want %q", got, TransportWebSocket)
	}
	if err := manager.SetTransport(TransportWebSocket); err != nil {
		t.Fatal(err)
	}
	got, err := storage.Read(SettingsScopeGlobal)
	const want = "{\n  \"transport\": \"web-socket\"\n}"
	if err != nil || got == nil {
		t.Fatalf("read stored transport: %v", err)
	}
	if *got != want {
		t.Fatalf("stored transport = %q, want %q", *got, want)
	}
}

func TestSettingsLoadMigratesLegacyFields(t *testing.T) {
	manager, _ := newInteractiveSettings(t, `{
		"queueMode": "all",
		"websockets": true,
		"skills": {"enableSkillCommands": true, "customDirectories": ["~/skills"]},
		"retry": {"maxDelayMs": 500, "provider": {"maxRetryDelayMs": 100}},
		"telemetry": false,
		"markdown": false,
		"futureSetting": {"kept": true}
	}`, `{}`)
	if manager.global.steeringMode == nil || *manager.global.steeringMode != QueueModeAll {
		t.Fatalf("legacy queue mode was not migrated: %v", manager.global.steeringMode)
	}
	// Like Rust, the raw migration writes "websocket", which the typed setting does not accept.
	if got := manager.GetTransport(); got != TransportAuto {
		t.Fatalf("legacy websockets setting resolved to %q, want %q", got, TransportAuto)
	}
	if manager.global.enableSkillCommands == nil || !*manager.global.enableSkillCommands {
		t.Fatal("legacy enableSkillCommands setting was not migrated")
	}
	if len(manager.global.skills) != 1 || manager.global.skills[0] != "~/skills" {
		t.Fatalf("legacy skill directories were not migrated: %v", manager.global.skills)
	}
	if manager.global.retry == nil || manager.global.retry.Provider == nil || manager.global.retry.Provider.MaxRetryDelayMs == nil || *manager.global.retry.Provider.MaxRetryDelayMs != 100 {
		t.Fatalf("existing provider retry delay was overwritten: %#v", manager.global.retry)
	}
	if manager.global.telemetry == nil || manager.global.telemetry.Enabled == nil || *manager.global.telemetry.Enabled {
		t.Fatalf("legacy telemetry setting was not migrated: %#v", manager.global.telemetry)
	}
	if manager.global.markdown != nil {
		t.Fatalf("invalid markdown setting was retained: %#v", manager.global.markdown)
	}
	if _, ok := manager.global.Extra["futureSetting"]; !ok {
		t.Fatal("unknown settings were lost during migration")
	}
}

func TestSettingsManagerSettersPersistAndReapplyRuntimeOverrides(t *testing.T) {
	manager, storage := newInteractiveSettings(t, `{}`, `{}`)
	runtimeProvider := "runtime"
	manager.ApplyOverrides(Settings{defaultProvider: &runtimeProvider})
	if err := manager.SetSteeringMode(QueueModeOneAtATime); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetFollowUpMode(QueueModeAll); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetDefaultThinkingLevel(ThinkingLevelHigh); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetTransport(TransportSSE); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetRlmMaxDepth(3); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetTelemetryEnabled(false); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetOnboardingShown(true); err != nil {
		t.Fatal(err)
	}
	if manager.GetSteeringMode() != QueueModeOneAtATime || manager.GetFollowUpMode() != QueueModeAll || *manager.GetDefaultThinkingLevel() != ThinkingLevelHigh || manager.GetTransport() != TransportSSE {
		t.Fatal("settings setters did not update merged values")
	}
	if provider := manager.GetDefaultProvider(); provider == nil || *provider != runtimeProvider {
		t.Fatalf("settings setter discarded runtime overrides: %v", provider)
	}
	reloaded := NewSettingsManager(storage)
	if reloaded.GetSteeringMode() != QueueModeOneAtATime || reloaded.GetFollowUpMode() != QueueModeAll || *reloaded.GetDefaultThinkingLevel() != ThinkingLevelHigh || reloaded.GetTransport() != TransportSSE || reloaded.GetTelemetryEnabled() || !reloaded.GetOnboardingShown() {
		t.Fatal("settings setters did not persist all settings")
	}
	if depth := reloaded.GetRlmMaxDepth(); depth == nil || *depth != 3 {
		t.Fatalf("settings setter did not persist RLM depth: %v", depth)
	}
}

func TestSettingsManagerAccessors(t *testing.T) {
	manager, _ := newInteractiveSettings(t, `{
		"onboardingCompleted": true,
		"defaultServiceTier": " FLEX ",
		"pythonCellTimeoutMs": 0,
		"agentInbox": {"enabled": false, "reminderIntervalMs": 0},
		"transport": "sse",
		"requestTiming": true,
		"sessionDir": "~/custom",
		"terminal": {"fullscreenMouse": false, "showImages": false},
		"markdown": {"codeBlockIndent": "\t"},
		"branchSummary": {"skipPrompt": true},
		"treeFilterMode": "all",
		"telemetry": {"enabled": true},
		"rlmMaxDepth": 4
	}`, `{"telemetry": {"enabled": false}}`)
	if !manager.GetOnboardingShown() || manager.GetDefaultServiceTier() != types.ServiceTierFlex {
		t.Fatal("onboarding fallback or service-tier parsing failed")
	}
	if manager.GetPythonCellTimeoutMs() != 0 || manager.GetAgentInboxEnabled() || manager.GetAgentInboxReminderIntervalMs() != 0 {
		t.Fatal("explicit zero or disabled inbox settings were not preserved")
	}
	if manager.GetTransport() != TransportSSE || !manager.GetRequestTiming() || !manager.GetBranchSummarySkipPrompt() {
		t.Fatal("settings manager accessors returned unexpected merged values")
	}
	if manager.GetCodeBlockIndent() != "\t" || manager.GetFullscreenMouse() || manager.GetShowImages() || manager.GetTreeFilterMode() != "all" {
		t.Fatal("terminal, markdown, or tree accessors returned unexpected values")
	}
	if manager.GetTelemetryEnabled() || manager.TelemetryEnabledSetting() == nil || *manager.TelemetryEnabledSetting() {
		t.Fatal("telemetry did not resolve conservatively across scopes")
	}
	if depth := manager.GetRlmMaxDepth(); depth == nil || *depth != 4 {
		t.Fatalf("global RLM depth was not returned: %v", depth)
	}
	t.Setenv("HOME", "/tmp/beehive-home")
	if directory := manager.GetSessionDir(); directory == nil || *directory != "/tmp/beehive-home/custom" {
		t.Fatalf("home-relative session directory was not expanded: %v", directory)
	}
}

func TestSettingsManagerAccessorDefaults(t *testing.T) {
	manager, _ := newInteractiveSettings(t, `{}`, `{}`)
	if manager.GetCodeBlockIndent() != "  " || !manager.GetFullscreenMouse() || !manager.GetShowImages() {
		t.Fatal("markdown or terminal defaults changed")
	}
	if manager.GetTreeFilterMode() != "user-only" || manager.GetDefaultServiceTier() != types.ServiceTierDefault {
		t.Fatal("tree-filter or service-tier defaults changed")
	}
	if manager.GetPythonCellTimeoutMs() != DefaultPythonCellTimeoutMS || !manager.GetAgentInboxEnabled() || manager.GetAgentInboxReminderIntervalMs() != DefaultAgentInboxReminderIntervalMS {
		t.Fatal("Python timeout or inbox defaults changed")
	}
	if manager.GetTransport() != TransportAuto || !manager.GetTelemetryEnabled() || manager.TelemetryEnabledSetting() != nil {
		t.Fatal("transport or telemetry defaults changed")
	}
}

func TestInvalidSettingsJSONIsReportedOnLoad(t *testing.T) {
	manager, _ := newInteractiveSettings(t, `{`, `{}`)
	if len(manager.Errors()) != 1 || manager.Errors()[0].Scope != SettingsScopeGlobal {
		t.Fatalf("invalid settings JSON was not reported: %v", manager.Errors())
	}
	if drained := manager.DrainErrors(); len(drained) != 1 || len(manager.Errors()) != 0 {
		t.Fatalf("settings errors were not drained: drained=%v remaining=%v", drained, manager.Errors())
	}
}

func TestProjectSettingsCannotSelectGlobalOnlyFeatures(t *testing.T) {
	manager, _ := newInteractiveSettings(t, `{}`, `{
		"defaultModel": "openai/gpt-5",
		"sessionDir": "/tmp/sessions",
		"shellPath": "/bin/sh",
		"shellCommandPrefix": "prefix",
		"npmCommand": ["npm"],
		"packages": [],
		"mcpServers": {"server": {}},
		"mcpCatalogSources": ["catalog.json"]
	}`)
	if manager.merged.defaultModel == nil || *manager.merged.defaultModel != "openai/gpt-5" {
		t.Fatalf("ordinary project override was ignored: %v", manager.merged.defaultModel)
	}
	if manager.merged.sessionDir != nil || manager.merged.shellPath != nil || manager.merged.shellCommandPrefix != nil || manager.merged.npmCommand != nil || manager.merged.packages != nil || manager.merged.mcpServers != nil || manager.merged.mcpCatalogSources != nil {
		t.Fatalf("project settings enabled global-only features: %#v", manager.merged)
	}
}
