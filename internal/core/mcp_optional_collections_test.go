package core

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestMcpServerConfigOptionalCollectionsRoundTrip(t *testing.T) {
	for _, input := range []string{
		`{"type":"stdio","command":"fixture"}`,
		`{"type":"stdio","command":"fixture","args":[],"env":{}}`,
		`{"type":"http","url":"https://example.invalid","headers":{}}`,
	} {
		t.Run(input, func(t *testing.T) {
			config, err := ParseMcpServerConfig([]byte(input))
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			var actual, expected any
			if err := json.Unmarshal(got, &actual); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(input), &expected); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(actual, expected) {
				t.Fatalf("got %s; want %s", got, input)
			}
		})
	}
}
