package types

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestModelJSONOptionalMetadata(t *testing.T) {
	featured := false
	compat := ModelCompat{Raw: NewOrderedObject()}
	for _, tc := range []struct {
		name  string
		model Model
		want  map[string]any
	}{
		{name: "absent", model: Model{}, want: map[string]any{}},
		{name: "present", model: Model{Featured: &featured, Compat: &compat, ThinkingLevelMap: map[ModelThinkingLevel]*string{}, Headers: map[string]string{}}, want: map[string]any{"featured": false, "compat": map[string]any{}, "thinkingLevelMap": map[string]any{}, "headers": map[string]any{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(tc.model)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			for key := range got {
				if key != "featured" && key != "compat" && key != "thinkingLevelMap" && key != "headers" {
					delete(got, key)
				}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("metadata = %#v, want %#v", got, tc.want)
			}
		})
	}
}
