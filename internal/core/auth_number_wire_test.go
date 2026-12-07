package core

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestAuthStorageRustNumberCorpus(t *testing.T) {
	// Captured offline from serde_json 1.0.154 with preserve_order and default float parsing.
	data, err := os.ReadFile("testdata/serde-json-numbers.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var fixture struct {
			Input     string  `json:"input"`
			Canonical *string `json:"canonical"`
		}
		if err := json.Unmarshal(row, &fixture); err != nil {
			t.Fatal(err)
		}
		t.Run(fixture.Input, func(t *testing.T) {
			input := `{"entry":{"numbers":[` + fixture.Input + `]}}`
			// An empty input is not a value; avoid forming a valid empty array.
			if fixture.Input == "" {
				input = `{"entry":}`
			}
			store, err := ParseStorageData(&input)
			if fixture.Canonical == nil {
				if err == nil {
					t.Fatal("accepted a value rejected by Rust")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := `{"numbers":[` + *fixture.Canonical + `]}`
			if got := string(store.Values["entry"]); got != want {
				t.Fatalf("entry = %s, want %s", got, want)
			}
		})
	}
}
