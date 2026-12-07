package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSettingsRoundTripPreservesOpaqueProviderOptions(t *testing.T) {
	const input = `{"providerOptions":{"example":{"ordered":{"z":9007199254740993,"a":[18446744073709551615,0.125]},"enabled":true}},"mcpServers":{"example":{"options":{"limit":9007199254740993}}},"rlmMaxDepth":9007199254740993}`
	var settings Settings
	if err := json.Unmarshal([]byte(input), &settings); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != input {
		t.Fatalf("round trip = %s, want %s", got, input)
	}
	manager, storage := newInteractiveSettings(t, input, `{}`)
	if err := manager.SetQuietStartup(true); err != nil {
		t.Fatal(err)
	}
	saved, err := storage.Read(SettingsScopeGlobal)
	if err != nil || saved == nil {
		t.Fatalf("read settings: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(*saved), &fields); err != nil {
		t.Fatal(err)
	}
	var original map[string]json.RawMessage
	if err := json.Unmarshal([]byte(input), &original); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"providerOptions", "mcpServers", "rlmMaxDepth"} {
		var before, after any
		beforeDecoder := json.NewDecoder(bytes.NewReader(original[key]))
		beforeDecoder.UseNumber()
		afterDecoder := json.NewDecoder(bytes.NewReader(fields[key]))
		afterDecoder.UseNumber()
		if err := beforeDecoder.Decode(&before); err != nil {
			t.Fatal(err)
		}
		if err := afterDecoder.Decode(&after); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(before, after) {
			t.Errorf("%s changed: %s", key, fields[key])
		}
	}
}

// The persistence path edits the original document, retaining unrelated key order.
func TestSettingsReadEditWritePreservesDocumentOrder(t *testing.T) {
	manager, storage := newInteractiveSettings(t, `{"future":1,"transport":"auto","defaultProvider":"example"}`, `{}`)
	if err := manager.SetTransport(TransportSSE); err != nil {
		t.Fatal(err)
	}
	raw, err := storage.Read(SettingsScopeGlobal)
	if err != nil || raw == nil {
		t.Fatalf("read settings: raw=%v err=%v", raw, err)
	}
	want := "{\n  \"future\": 1,\n  \"transport\": \"sse\",\n  \"defaultProvider\": \"example\"\n}"
	if *raw != want {
		t.Fatalf("settings bytes mismatch:\ngot  %s\nwant %s", *raw, want)
	}
}

// Rust Settings uses Option<Vec<String>>; null elements invalidate the field.
func TestSettingsStringListsRejectNullElements(t *testing.T) {
	for _, key := range []string{"recentModels", "npmCommand", "mcpCatalogSources", "skills", "prompts", "enabledModels", "allowedModels"} {
		for _, value := range []string{`null`, `[]`, `["valid", ""]`} {
			var valid Settings
			if err := json.Unmarshal([]byte(`{"`+key+`":`+value+`}`), &valid); err != nil {
				t.Errorf("%s: valid value %s rejected: %v", key, value, err)
			}
		}
		raw := json.RawMessage(`{"` + key + `":["valid",null],"future":true}`)
		var strict Settings
		if err := json.Unmarshal(raw, &strict); err == nil {
			t.Errorf("%s: strict decode accepted null element", key)
		}
		loaded := FromValueLenient(raw)
		out, err := json.Marshal(loaded)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(out, &fields); err != nil {
			t.Fatal(err)
		}
		if _, exists := fields[key]; exists {
			t.Errorf("%s: lenient load retained invalid list: %s", key, out)
		}
		if string(fields["future"]) != "true" {
			t.Errorf("%s: lost unknown field: %s", key, out)
		}
	}
}

func TestSettingsNullMarkdownMigrationPersistsRustOrder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"markdown":null,"transport":"auto","future":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	manager := CreateSettingsManager(dir, dir)
	if err := manager.SetTransport(TransportSSE); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"future\": 1,\n  \"transport\": \"sse\"\n}"
	if string(got) != want {
		t.Fatalf("persisted settings = %s, want %s", got, want)
	}
}
