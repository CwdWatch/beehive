package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func newInteractiveSettings(t *testing.T, global, project string) (*SettingsManager, *InMemorySettingsStorage) {
	t.Helper()
	storage := &InMemorySettingsStorage{}
	if err := storage.WithLock(SettingsScopeGlobal, func(*string) *string { return &global }); err != nil {
		t.Fatal(err)
	}
	if err := storage.WithLock(SettingsScopeProject, func(*string) *string { return &project }); err != nil {
		t.Fatal(err)
	}
	return NewSettingsManager(storage), storage
}

func TestRetryPolicyPreservesLargeIntegerSettings(t *testing.T) {
	settings, _ := newInteractiveSettings(t, `{"retry":{"baseDelayMs":9007199254740993,"provider":{"maxRetryDelayMs":18446744073709551615}}}`, `{}`)
	got := settings.GetProviderRetryPolicy()
	want := DefaultProviderRetryPolicy
	want.BaseDelayMS = 9007199254740993
	want.MaxRetryDelayMS = ^uint64(0)
	if got != want {
		t.Fatalf("provider retry policy = %#v, want %#v", got, want)
	}
}

func TestProviderRetryAndFailoverPoliciesUseMergedSettings(t *testing.T) {
	settings, _ := newInteractiveSettings(t,
		`{"retry":{"enabled":false,"maxRetries":4294967297,"baseDelayMs":250,"provider":{"maxRetryDelayMs":9000},"failover":{"enabled":false,"maxRetries":2,"baseDelayMs":300,"maxDelayMs":5000}}}`,
		`{"retry":{"maxRetries":4,"failover":{"baseDelayMs":700}}}`)
	wantRetry := ProviderRetryPolicy{Enabled: false, MaxRetries: 4, BaseDelayMS: 250, MaxRetryDelayMS: 9000, MaxDelayMS: UnboundedBackoffMS}
	if got := settings.GetProviderRetryPolicy(); got != wantRetry {
		t.Fatalf("provider retry policy = %#v, want %#v", got, wantRetry)
	}
	wantFailover := ProviderFailoverPolicy{Enabled: false, MaxRetries: 2, BaseDelayMS: 700, MaxDelayMS: 5000}
	if got := settings.GetProviderFailoverPolicy(); got != wantFailover {
		t.Fatalf("provider failover policy = %#v, want %#v", got, wantFailover)
	}
	settings, _ = newInteractiveSettings(t, `{}`, `{}`)
	if got := settings.GetProviderRetryPolicy(); got != DefaultProviderRetryPolicy {
		t.Fatalf("provider retry default = %#v, want %#v", got, DefaultProviderRetryPolicy)
	}
	if got := settings.GetProviderFailoverPolicy(); got != DefaultProviderFailoverPolicy {
		t.Fatalf("provider failover default = %#v, want %#v", got, DefaultProviderFailoverPolicy)
	}
}

func TestProviderParkPolicyUsesMergedWaitForUsageSettings(t *testing.T) {
	settings, _ := newInteractiveSettings(t, `{"retry":{"provider":{"waitForUsage":{"pauseUntilReset":false,"maxPauseMs":1234,"maxParks":5}}}}`, `{}`)
	if got := settings.GetProviderParkPolicy(); got != (ProviderParkPolicy{PauseUntilReset: false, MaxPauseMS: 1234, MaxParks: 5}) {
		t.Fatalf("provider park policy = %#v", got)
	}
	settings, _ = newInteractiveSettings(t, `{}`, `{}`)
	if got := settings.GetProviderParkPolicy(); got != DefaultProviderParkPolicy {
		t.Fatalf("provider park default = %#v, want %#v", got, DefaultProviderParkPolicy)
	}
}

func TestHarnessRefinementsSettingIsGlobalOnly(t *testing.T) {
	settings, _ := newInteractiveSettings(t, `{"harnessRefinements":false}`, `{"harnessRefinements":true}`)
	if settings.GetHarnessRefinements() {
		t.Fatal("project setting overrode the global harness switch")
	}
	settings, _ = newInteractiveSettings(t, `{"harnessRefinements":true}`, `{"harnessRefinements":false}`)
	if !settings.GetHarnessRefinements() {
		t.Fatal("project setting disabled the global harness switch")
	}
}

func TestInteractiveSettingsPreserveOptionalModelLists(t *testing.T) {
	settings, storage := newInteractiveSettings(t, `{}`, `{"enabledModels":["project/model"]}`)
	models := settings.GetEnabledModels()
	if models == nil || len(*models) != 1 || (*models)[0] != "project/model" {
		t.Fatalf("project enabled models were not merged: %v", models)
	}
	settings, storage = newInteractiveSettings(t, `{}`, `{}`)
	empty := []string{}
	if err := settings.SetEnabledModels(&empty); err != nil {
		t.Fatal(err)
	}
	models = settings.GetEnabledModels()
	if models == nil || len(*models) != 0 {
		t.Fatalf("explicit empty enabled-model filter was lost: %v", models)
	}
	stored, err := storage.Read(SettingsScopeGlobal)
	if err != nil || stored == nil || !strings.Contains(*stored, `"enabledModels": []`) {
		t.Fatalf("explicit empty list was not persisted: %v, %v", stored, err)
	}
	if err := settings.SetEnabledModels(nil); err != nil {
		t.Fatal(err)
	}
	if models = settings.GetEnabledModels(); models != nil {
		t.Fatalf("cleared enabled-model filter was not absent: %v", models)
	}
	if err := settings.SetAllowedModels([]string{}); err != nil {
		t.Fatal(err)
	}
	allowed := settings.GetAllowedModels()
	if allowed != nil {
		t.Fatalf("empty allowlist should be unrestricted: %#v", allowed)
	}
}

func TestIdleEvictionRejectsNonRustNumericSyntax(t *testing.T) {
	settings, _ := newInteractiveSettings(t, `{}`, `{}`)
	for _, value := range []string{"0x1p2", "1_0"} {
		if err := settings.SetIdleEvictionMinutes(value); err == nil {
			t.Errorf("accepted non-decimal idle eviction value %q", value)
		}
	}
}

func TestInteractiveSettingsIdleEvictionAndMermaidParity(t *testing.T) {
	settings, storage := newInteractiveSettings(t, `{"idleEvictionMinutes":2.5,"markdown":{"mermaid":"invalid"}}`, `{}`)
	if got := settings.GetIdleEvictionMinutes(); got != "2.5" {
		t.Fatalf("idle eviction value=%q", got)
	}
	if got := settings.GetMermaidRenderingMode(); got != "streaming" {
		t.Fatalf("unknown Mermaid mode should default to streaming: %q", got)
	}
	if err := settings.SetIdleEvictionMinutes("off"); err != nil {
		t.Fatal(err)
	}
	if got := settings.GetIdleEvictionMinutes(); got != "off" {
		t.Fatalf("idle eviction mode=%q", got)
	}
	if err := settings.SetIdleEvictionMinutes("NaN"); err == nil {
		t.Fatal("non-finite idle eviction value was accepted")
	}
	if err := settings.SetMermaidRenderingMode("final"); err != nil {
		t.Fatal(err)
	}
	if got := settings.GetMermaidRenderingMode(); got != "final" {
		t.Fatalf("Mermaid mode=%q", got)
	}
	if err := settings.SetMermaidRenderingMode("unknown"); err == nil {
		t.Fatal("unknown Mermaid mode was accepted")
	}
	if err := settings.SetShowImages(true); err != nil {
		t.Fatal(err)
	}
	if settings.global.terminal == nil || settings.global.terminal.ShowImages == nil || !*settings.global.terminal.ShowImages {
		t.Fatal("show-images setting was not written globally")
	}
	stored, err := storage.Read(SettingsScopeGlobal)
	if err != nil || stored == nil {
		t.Fatalf("global settings were not stored: %v", err)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(*stored), &document); err != nil || document["idleEvictionMinutes"] != "off" {
		t.Fatalf("stored settings=%v err=%v", document, err)
	}
}
func TestRetryEnabledPersistsInGlobalSettings(t *testing.T) {
	settings, storage := newInteractiveSettings(t, `{}`, `{}`)
	if err := settings.SetRetryEnabled(true); err != nil {
		t.Fatal(err)
	}
	if retry := settings.Settings().retry; retry == nil || retry.Enabled == nil || !*retry.Enabled {
		t.Fatalf("merged retry settings = %#v", retry)
	}
	stored, err := storage.Read(SettingsScopeGlobal)
	if err != nil || stored == nil {
		t.Fatalf("read global settings = %v, %v", stored, err)
	}
	var saved Settings
	if err := json.Unmarshal([]byte(*stored), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.retry == nil || saved.retry.Enabled == nil || !*saved.retry.Enabled {
		t.Fatalf("persisted retry settings = %#v", saved.retry)
	}
}
