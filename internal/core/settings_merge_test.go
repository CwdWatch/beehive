package core

import "testing"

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
	if manager.global.transport == nil || *manager.global.transport != "websocket" {
		t.Fatalf("legacy websockets setting was not migrated: %v", manager.global.transport)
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

func TestInvalidSettingsJSONIsReportedOnLoad(t *testing.T) {
	manager, _ := newInteractiveSettings(t, `{`, `{}`)
	if len(manager.Errors()) != 1 || manager.Errors()[0].Scope != SettingsScopeGlobal {
		t.Fatalf("invalid settings JSON was not reported: %v", manager.Errors())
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
