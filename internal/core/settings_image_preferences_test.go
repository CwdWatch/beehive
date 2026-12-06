package core

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestImagePreferenceMergedFixtures(t *testing.T) {
	cases := []struct {
		name, global, project, overrides string
		model                            *string
		blocked                          bool
	}{
		{name: "defaults", global: `{}`, project: `{}`, overrides: `{}`},
		{name: "global values", global: `{"imageModel":"  battery/vision  ","images":{"blockImages":true}}`, project: `{}`, overrides: `{}`, model: stringPointer("battery/vision"), blocked: true},
		{name: "project overrides", global: `{"imageModel":"global","images":{"blockImages":true}}`, project: `{"imageModel":" project ","images":{"blockImages":false}}`, overrides: `{}`, model: stringPointer("project")},
		{name: "nested merge and blank model", global: `{"imageModel":"global","images":{"blockImages":true}}`, project: `{"imageModel":"   ","images":{"autoResize":false}}`, overrides: `{}`, blocked: true},
		{name: "runtime overrides", global: `{"imageModel":"global","images":{"blockImages":true}}`, project: `{}`, overrides: `{"imageModel":"runtime","images":{"blockImages":false}}`, model: stringPointer("runtime")},
		{name: "null leaves inherited values", global: `{"imageModel":"global","images":{"blockImages":true}}`, project: `{"imageModel":null,"images":{"blockImages":null}}`, overrides: `{}`, model: stringPointer("global"), blocked: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, _ := newInteractiveSettings(t, tc.global, tc.project)
			manager.ApplyOverrides(FromValueLenient(json.RawMessage(tc.overrides)))
			if got := manager.GetImageModel(); !reflect.DeepEqual(got, tc.model) {
				t.Errorf("image model = %v, want %v", got, tc.model)
			}
			if got := manager.GetBlockImages(); got != tc.blocked {
				t.Errorf("block images = %v, want %v", got, tc.blocked)
			}
		})
	}
}
