package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func NewInMemorySettingsManager(initial Settings) *SettingsManager {
	storage := &InMemorySettingsStorage{}
	content := ""
	if data, err := json.MarshalIndent(initial, "", "  "); err == nil {
		content = string(data)
	}
	_ = storage.WithLock(SettingsScopeGlobal, func(*string) *string { return &content })
	return NewSettingsManager(storage)
}

func TestSettingsReloadAndReopenOverrideLifecycle(t *testing.T) {
	disk, runtime := "disk", "runtime"
	manager := NewInMemorySettingsManager(Settings{defaultProvider: &disk})
	manager.ApplyOverrides(Settings{defaultProvider: &runtime})
	if err := manager.Reload(); err != nil {
		t.Fatal(err)
	}
	if got := manager.GetDefaultProvider(); got == nil || *got != disk {
		t.Fatalf("reload default provider = %v, want %q", got, disk)
	}
	if got := manager.Reopen().GetDefaultProvider(); got == nil || *got != runtime {
		t.Fatalf("reopen default provider = %v, want %q", got, runtime)
	}
}

func TestSettingsPackageUpdatesNormalizeSerdeValues(t *testing.T) {
	manager, storage := newInteractiveSettings(t, `{}`, `{}`)
	packages := []json.RawMessage{json.RawMessage(`{"number":1e+01,"zero":-0,"duplicate":1,"duplicate":2}`)}
	manager.SetPackages(packages)
	manager.SetProjectPackages(packages)
	for _, scope := range []SettingsScope{SettingsScopeGlobal, SettingsScopeProject} {
		raw, err := storage.Read(scope)
		if err != nil || raw == nil {
			t.Fatalf("read %v: %v", scope, err)
		}
		var doc struct {
			Packages []json.RawMessage `json:"packages"`
		}
		if err := json.Unmarshal([]byte(*raw), &doc); err != nil {
			t.Fatal(err)
		}
		want := `{"number":10.0,"zero":-0.0,"duplicate":2}`
		var compacted bytes.Buffer
		if err := json.Compact(&compacted, doc.Packages[0]); err != nil {
			t.Fatal(err)
		}
		if got := compacted.String(); got != want {
			t.Fatalf("%v package = %s, want %s", scope, got, want)
		}
	}
}

func TestSettingsPersistenceNormalizesRetainedNumbers(t *testing.T) {
	input := `{"future":{"values":[1e+01,1.2300,-0,18446744073709551615]}}`
	manager, storage := newInteractiveSettings(t, input, input)
	if err := manager.SetDefaultProvider("local"); err != nil {
		t.Fatal(err)
	}
	manager.SetProjectResourceArray("prompts", []string{"notes"})
	for _, scope := range []SettingsScope{SettingsScopeGlobal, SettingsScopeProject} {
		raw, err := storage.Read(scope)
		if err != nil || raw == nil {
			t.Fatalf("read %v settings: raw=%v err=%v", scope, raw, err)
		}
		var document struct {
			Future struct {
				Values []json.RawMessage `json:"values"`
			} `json:"future"`
		}
		if err := json.Unmarshal([]byte(*raw), &document); err != nil {
			t.Fatal(err)
		}
		want := []json.RawMessage{json.RawMessage("10.0"), json.RawMessage("1.23"), json.RawMessage("-0.0"), json.RawMessage("18446744073709551615")}
		if !reflect.DeepEqual(document.Future.Values, want) {
			t.Fatalf("%v retained numbers = %s, want %s", scope, document.Future.Values, want)
		}
	}
}

func TestSettingsPersistencePreservesUnicodeAndLiteralHTML(t *testing.T) {
	manager, storage := newInteractiveSettings(t, `{"theme":"夜 <b>&</b>","future":{"path":"~/雪<&>"}}`, `{}`)
	if err := manager.SetDefaultProvider("提供者 <local>&"); err != nil {
		t.Fatal(err)
	}
	raw, err := storage.Read(SettingsScopeGlobal)
	if err != nil || raw == nil {
		t.Fatalf("read settings: raw=%v err=%v", raw, err)
	}
	want := "{\n  \"theme\": \"夜 <b>&</b>\",\n  \"future\": {\n    \"path\": \"~/雪<&>\"\n  },\n  \"defaultProvider\": \"提供者 <local>&\"\n}"
	if *raw != want {
		t.Fatalf("persisted settings = %s, want %s", *raw, want)
	}
}

func TestSettingsPersistenceUnicodeSeparatorsAndLiteralEscapes(t *testing.T) {
	manager, storage := newInteractiveSettings(t, `{"future":"\u2028\u2029 \\u2028 \\u2029"}`, `{}`)
	if err := manager.SetDefaultProvider("a\u2028b\u2029c"); err != nil {
		t.Fatal(err)
	}
	raw, err := storage.Read(SettingsScopeGlobal)
	if err != nil || raw == nil {
		t.Fatalf("read settings: raw=%v err=%v", raw, err)
	}
	want := "{\n  \"future\": \"\u2028\u2029 \\\\u2028 \\\\u2029\",\n  \"defaultProvider\": \"a\u2028b\u2029c\"\n}"
	if *raw != want {
		t.Fatalf("persisted settings = %q, want %q", *raw, want)
	}
}

func TestSettingsSaveMovesExistingSkillsLikeRustMigration(t *testing.T) {
	manager, storage := newInteractiveSettings(t, `{"first":1,"skills":["dir"],"middle":2,"last":3}`, `{}`)
	if err := manager.SetTransport(TransportSSE); err != nil {
		t.Fatal(err)
	}
	raw, err := storage.Read(SettingsScopeGlobal)
	if err != nil || raw == nil {
		t.Fatalf("read settings: raw=%v err=%v", raw, err)
	}
	var document types.OrderedObject
	if err := json.Unmarshal([]byte(*raw), &document); err != nil {
		t.Fatal(err)
	}
	want := []string{"first", "last", "middle", "skills", "transport"}
	if !reflect.DeepEqual(document.Keys, want) {
		t.Fatalf("persisted field order = %v, want %v", document.Keys, want)
	}
}

func TestSettingsManagerMergesChangedFieldsIntoFreshDocument(t *testing.T) {
	manager, storage := newInteractiveSettings(t, `{
		"defaultProvider": "first",
		"future": {"kept": true}
	}`, `{}`)
	if err := storage.WithLock(SettingsScopeGlobal, func(current *string) *string {
		var document map[string]any
		if err := json.Unmarshal([]byte(*current), &document); err != nil {
			t.Fatal(err)
		}
		document["concurrentField"] = "preserved"
		data, err := json.Marshal(document)
		if err != nil {
			t.Fatal(err)
		}
		content := string(data)
		return &content
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetTransport(TransportSSE); err != nil {
		t.Fatal(err)
	}
	raw, err := storage.Read(SettingsScopeGlobal)
	if err != nil || raw == nil {
		t.Fatalf("read settings after setters: raw=%v err=%v", raw, err)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(*raw), &document); err != nil {
		t.Fatal(err)
	}
	if document["defaultProvider"] != "first" || document["concurrentField"] != "preserved" {
		t.Fatalf("unmodified settings were lost: %s", *raw)
	}
	if document["future"].(map[string]any)["kept"] != true {
		t.Fatalf("unknown settings were lost: %s", *raw)
	}
	if document["transport"] != string(TransportSSE) {
		t.Fatalf("changed settings were not merged: %s", *raw)
	}
}

func TestSettingsManagerResourceAndProjectPackagePersistence(t *testing.T) {
	manager, storage := newInteractiveSettings(t, `{"unknown": true}`, `{"packages": [{"name":"old"}]}`)
	if packages := manager.ProjectPackagesForRemoval(); len(packages) != 1 || string(packages[0]) != `{"name":"old"}` {
		t.Fatalf("project package removal list was not loaded: %s", packages)
	}
	manager.SetPackages([]json.RawMessage{json.RawMessage(`{"name":"global"}`)})
	manager.SetGlobalResourceArray("skills", []string{"~/.beehive/skills"})
	manager.SetProjectPackages([]json.RawMessage{json.RawMessage(`{"name":"new"}`)})
	manager.SetProjectResourceArray("prompts", []string{"project-prompts"})
	if len(manager.Settings().packages) != 1 || string(manager.Settings().packages[0]) != `{"name":"global"}` {
		t.Fatalf("global packages not active: %s", manager.Settings().packages)
	}
	if len(manager.ProjectPackagesForRemoval()) != 1 || string(manager.ProjectPackagesForRemoval()[0]) != `{"name":"new"}` {
		t.Fatalf("project package list not updated: %s", manager.ProjectPackagesForRemoval())
	}
	if len(manager.Settings().skills) != 1 || len(manager.Settings().prompts) != 1 {
		t.Fatalf("resource arrays were not merged: %#v", manager.Settings())
	}
	global, err := storage.Read(SettingsScopeGlobal)
	if err != nil || global == nil {
		t.Fatalf("global read failed: raw=%v err=%v", global, err)
	}
	project, err := storage.Read(SettingsScopeProject)
	if err != nil || project == nil {
		t.Fatalf("project read failed: raw=%v err=%v", project, err)
	}
	if *global == "" || *project == "" {
		t.Fatal("resource settings were not persisted")
	}
	if manager.GlobalRaw() == nil {
		t.Fatal("global raw settings document was not retained")
	}
}

func TestSettingsManagerDoesNotOverwriteInvalidSettingsForFieldUpdates(t *testing.T) {
	manager, storage := newInteractiveSettings(t, `{`, `{}`)
	if err := manager.SetTransport(TransportSSE); err == nil {
		t.Fatal("setter succeeded after settings load failed")
	}
	raw, err := storage.Read(SettingsScopeGlobal)
	if err != nil || raw == nil || *raw != `{` {
		t.Fatalf("invalid document was overwritten: raw=%v err=%v", raw, err)
	}
	if len(manager.Errors()) < 2 {
		t.Fatalf("field update did not report load and save warnings: %v", manager.Errors())
	}
}

func TestSettingsConcurrentDuplicateValuesRespectSerdeParsing(t *testing.T) {
	for _, tc := range []struct {
		name      string
		current   string
		wantError bool
	}{
		{"valid", `{"future":{"key":1,"key":2},"future":{"key":3,"key":4}}`, false},
		{"invalid overwritten", `{"future":1e9999,"future":2}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, storage := newInteractiveSettings(t, `{}`, `{}`)
			if err := storage.WithLock(SettingsScopeGlobal, func(*string) *string { return &tc.current }); err != nil {
				t.Fatal(err)
			}
			err := manager.SetTransport(TransportSSE)
			if (err != nil) != tc.wantError {
				t.Fatalf("SetTransport error = %v, wantError %v", err, tc.wantError)
			}
			raw, err := storage.Read(SettingsScopeGlobal)
			if err != nil || raw == nil {
				t.Fatalf("read: %v", err)
			}
			if tc.wantError && *raw != tc.current {
				t.Fatalf("invalid settings overwritten: %s", *raw)
			}
			if !tc.wantError {
				var doc map[string]json.RawMessage
				var future map[string]int
				if err := json.Unmarshal([]byte(*raw), &doc); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(doc["future"], &future); err != nil || !reflect.DeepEqual(future, map[string]int{"key": 4}) {
					t.Fatalf("duplicate retained value = %s (err %v)", *raw, err)
				}
			}
		})
	}
}

func TestSettingsSetterCreatesAbsentGlobalFile(t *testing.T) {
	storage := NewFileSettingsStorage(t.TempDir(), t.TempDir())
	manager := NewSettingsManager(storage)
	if err := manager.SetTransport(TransportSSE); err != nil {
		t.Fatal(err)
	}
	raw, err := storage.Read(SettingsScopeGlobal)
	if err != nil || raw == nil {
		t.Fatalf("settings not created: raw=%v err=%v", raw, err)
	}
	if got := NewSettingsManager(storage).GetTransport(); got != TransportSSE {
		t.Fatalf("transport = %v, want %v", got, TransportSSE)
	}
}

func TestResourcePersistenceDoesNotReplaceGlobalRawSnapshot(t *testing.T) {
	manager, storage := newInteractiveSettings(t, `{"unknown":true}`, `{}`)
	before := string(manager.GlobalRaw())
	manager.SetGlobalResourceArray("prompts", []string{"notes"})
	if got := string(manager.GlobalRaw()); got != before {
		t.Fatalf("global raw snapshot changed: got %s, want %s", got, before)
	}
	raw, err := storage.Read(SettingsScopeGlobal)
	if err != nil || raw == nil {
		t.Fatalf("read settings: raw=%v err=%v", raw, err)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal([]byte(*raw), &document); err != nil {
		t.Fatal(err)
	}
	var prompts []string
	if err := json.Unmarshal(document["prompts"], &prompts); err != nil || !reflect.DeepEqual(prompts, []string{"notes"}) {
		t.Fatalf("prompts not persisted: %s", *raw)
	}
}

func TestFailedSetterDoesNotChangeMemoryOrLaterWrites(t *testing.T) {
	storage := &failingSettingsStorage{InMemorySettingsStorage: &InMemorySettingsStorage{}}
	manager := NewSettingsManager(storage)
	if err := manager.SetDefaultProvider("original"); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetRetryEnabled(true); err != nil {
		t.Fatal(err)
	}
	manager.RecordModelUse("provider", "model")
	storage.fail = true
	if err := manager.SetRetryEnabled(false); err == nil {
		t.Fatal("nested setter succeeded")
	}
	if retry := manager.Settings().retry; retry == nil || retry.Enabled == nil || !*retry.Enabled {
		t.Fatalf("retry after failed setter = %v", retry)
	}
	if err := manager.SetDefaultProvider("failed"); err == nil {
		t.Fatal("setter succeeded")
	}
	if got := manager.GetDefaultProvider(); got == nil || *got != "original" {
		t.Fatalf("provider after failed setter = %v", got)
	}
	storage.fail = false
	if err := manager.SetTransport(TransportSSE); err != nil {
		t.Fatal(err)
	}
	fresh := NewSettingsManager(storage)
	if got := fresh.GetDefaultProvider(); got == nil || *got != "original" {
		t.Fatalf("persisted provider = %v", got)
	}
	if got := fresh.GetRecentModels(); !reflect.DeepEqual(got, []string{"provider/model"}) {
		t.Fatalf("recent models = %v", got)
	}
}

type failingSettingsStorage struct {
	*InMemorySettingsStorage
	fail bool
}

func (s *failingSettingsStorage) WithLock(scope SettingsScope, fn func(*string) *string) error {
	if s.fail {
		return fmt.Errorf("write failed")
	}
	return s.InMemorySettingsStorage.WithLock(scope, fn)
}
