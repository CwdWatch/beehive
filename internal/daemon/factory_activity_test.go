package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFactoryActivityResponsePreservesIntegerPrecision(t *testing.T) {
	for name, result := range map[string]any{
		"raw": json.RawMessage(`{"nested":{"value":9007199254740993}}`),
		"struct": struct {
			Nested struct {
				Value uint64 `json:"value"`
			} `json:"nested"`
		}{Nested: struct {
			Value uint64 `json:"value"`
		}{Value: 9007199254740993}},
	} {
		t.Run(name, func(t *testing.T) {
			data, err := factoryActivityResultMap(result)
			if err != nil {
				t.Fatal(err)
			}
			wire, err := json.Marshal(responseSuccess(nil, "factory_activity", data))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(wire), `"value":9007199254740993`) {
				t.Fatalf("integer changed in response: %s", wire)
			}
		})
	}
}
