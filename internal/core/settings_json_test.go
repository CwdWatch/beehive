package core

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestSettingsDecodeMatchesFieldNamesExactly(t *testing.T) {
	raw := json.RawMessage(`{"DefaultProvider":"wrong", "defaultProvider":"right", "compaction":{"ReserveTokens":"ignored", "reserveTokens":42, "REMOTE":true}, "futureSetting":{"x":1}}`)
	settings := FromValueLenient(raw)
	if settings.defaultProvider == nil || *settings.defaultProvider != "right" {
		t.Fatalf("defaultProvider = %v", settings.defaultProvider)
	}
	if settings.compaction == nil || settings.compaction.ReserveTokens == nil || *settings.compaction.ReserveTokens != 42 || settings.compaction.Remote != nil {
		t.Fatalf("compaction = %+v", settings.compaction)
	}
	if string(settings.Extra["DefaultProvider"]) != `"wrong"` || string(settings.Extra["futureSetting"]) != `{"x":1}` {
		t.Fatalf("extra = %s", settings.Extra)
	}
	var direct Settings
	if err := json.Unmarshal(raw, &direct); err != nil {
		t.Fatal(err)
	}
	if direct.compaction == nil || direct.compaction.ReserveTokens == nil || *direct.compaction.ReserveTokens != 42 || direct.compaction.Remote != nil {
		t.Fatalf("direct compaction = %+v", direct.compaction)
	}
}

func TestSettingsFixtureRoundTripsUnknownKeysAndOrder(t *testing.T) {
	original, err := os.ReadFile("testdata/settings.json")
	if err != nil {
		t.Fatal(err)
	}
	storage := &InMemorySettingsStorage{}
	content := string(original)
	if err := storage.WithLock(SettingsScopeGlobal, func(*string) *string { return &content }); err != nil {
		t.Fatal(err)
	}
	settings := NewSettingsManager(storage)
	if settings.GetHarnessRefinements() {
		t.Fatal("global harness-refinement setting was not loaded")
	}
	if err := settings.SetQuietStartup(true); err != nil {
		t.Fatal(err)
	}
	saved, err := storage.Read(SettingsScopeGlobal)
	if err != nil || saved == nil {
		t.Fatalf("settings were not saved: %v", err)
	}
	var before, after types.OrderedObject
	if err := json.Unmarshal(original, &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(*saved), &after); err != nil {
		t.Fatal(err)
	}
	// Rust swap-removes skills during migration and reinserts it before saving.
	wantKeys := []string{"defaultProvider", "defaultModel", "recentModels", "terminal", "compaction", "harnessRefinements", "enabledModels", "npmCommand", "mcpCatalogSources", "futureSetting", "prompts", "skills", "quietStartup"}
	if !slices.Equal(after.Keys, wantKeys) {
		t.Fatalf("keys after write: got %v, want %v", after.Keys, wantKeys)
	}
	for _, key := range []string{"npmCommand", "mcpCatalogSources", "skills", "prompts"} {
		if string(after.Values[key]) != "[]" {
			t.Fatalf("empty optional list %q was not preserved: %s", key, after.Values[key])
		}
	}
	var beforeFuture, afterFuture types.OrderedObject
	if err := json.Unmarshal(before.Values["futureSetting"], &beforeFuture); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(after.Values["futureSetting"], &afterFuture); err != nil {
		t.Fatal(err)
	}
	if len(beforeFuture.Keys) != len(afterFuture.Keys) || beforeFuture.Keys[0] != afterFuture.Keys[0] || beforeFuture.Keys[1] != afterFuture.Keys[1] {
		t.Fatalf("unknown nested keys changed: before=%v after=%v", beforeFuture.Keys, afterFuture.Keys)
	}
	for _, key := range beforeFuture.Keys {
		if string(beforeFuture.Values[key]) != string(afterFuture.Values[key]) {
			t.Fatalf("unknown value %q changed: %s", key, afterFuture.Values[key])
		}
	}
	var output map[string]json.RawMessage
	if err := json.Unmarshal([]byte(*saved), &output); err != nil {
		t.Fatal(err)
	}
	if string(output["quietStartup"]) != "true" {
		t.Fatalf("updated setting was not written: %s", output["quietStartup"])
	}
}

func TestSettingsMcpServersRequiresObject(t *testing.T) {
	for _, raw := range []string{`[]`, `"server"`, `42`, `true`} {
		settings := FromValueLenient(json.RawMessage(`{"mcpServers":` + raw + `,"future":true}`))
		if settings.mcpServers != nil || string(settings.Extra["future"]) != "true" {
			t.Fatalf("invalid mcpServers %s was not dropped: %#v", raw, settings)
		}
	}
	settings := FromValueLenient(json.RawMessage(`{"mcpServers":{"server":{"future":true}}}`))
	if settings.mcpServers == nil || string(*settings.mcpServers) != `{"server":{"future":true}}` {
		t.Fatalf("valid mcpServers was not retained: %#v", settings.mcpServers)
	}
}
