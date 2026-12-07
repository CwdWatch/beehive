package core

import (
	"encoding/json"
	"testing"
)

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
