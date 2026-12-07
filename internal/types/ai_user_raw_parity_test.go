package types

import (
	"encoding/json"
	"testing"
)

func TestUserContentBlockRawJSONValues(t *testing.T) {
	for _, input := range []string{`null`, `true`, `42`, `"opaque"`, `[1,{"z":2,"a":3}]`, `{"type":7,"value":1}`} {
		t.Run(input, func(t *testing.T) {
			var block UserContentBlock
			if err := json.Unmarshal([]byte(input), &block); err != nil {
				t.Fatalf("unmarshal %s: %v", input, err)
			}
			got, err := json.Marshal(block)
			if err != nil {
				t.Fatalf("marshal %s: %v", input, err)
			}
			if string(got) != input {
				t.Fatalf("got %s, want %s", got, input)
			}
		})
	}
}

func TestUserContentBlockTextSignatureValidation(t *testing.T) {
	for _, tc := range []struct {
		input, want string
		invalid     bool
	}{
		{`{"type":"text","text":"hello","textSignature":3}`, "", true},
		{`{"type":"text","text":"hello","textSignature":{}}`, "", true},
		{`{"type":"text","text":"hello","textSignature":null}`, `{"text":"hello","type":"text"}`, false},
		{`{"type":"text","text":"hello","textSignature":"sig"}`, `{"text":"hello","textSignature":"sig","type":"text"}`, false},
	} {
		t.Run(tc.input, func(t *testing.T) {
			var block UserContentBlock
			err := json.Unmarshal([]byte(tc.input), &block)
			if tc.invalid {
				if err == nil {
					t.Fatalf("accepted invalid textSignature: %s", tc.input)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(block)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}
