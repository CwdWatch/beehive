package ai

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestUserBlockPayloadForCanonicalOpaqueJSON(t *testing.T) {
	block := types.UserContentBlock{Raw: json.RawMessage(`{ "value": "<x>", "type": "custom" }`)}
	got := UserBlockPayloadFor(block)
	want := UserBlockPayload{Kind: "opaque", Opaque: `{"value":"<x>","type":"custom"}`}
	if got != want {
		t.Fatalf("UserBlockPayloadFor() = %#v, want %#v", got, want)
	}
}

func TestUserBlockPayloadForRawFields(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want UserBlockPayload
	}{
		{"raw text wins over image", `{"type":"other","text":"hello","data":"abc","mimeType":"image/png"}`, UserBlockPayload{Kind: "text", Text: "hello"}},
		{"raw image", `{"data":"abc","mimeType":"image/png"}`, UserBlockPayload{Kind: "image", Data: "abc", MimeType: "image/png"}},
		{"null text falls through to image", `{"text":null,"data":"abc","mimeType":"image/png"}`, UserBlockPayload{Kind: "image", Data: "abc", MimeType: "image/png"}},
		{"null text is opaque", `{"text":null}`, UserBlockPayload{Kind: "opaque", Opaque: `{"text":null}`}},
		{"known video stays video", `{"type":"video","text":"ignored","data":"abc","mimeType":"video/mp4"}`, UserBlockPayload{Kind: "video", Data: "abc", MimeType: "video/mp4"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var block types.UserContentBlock
			if err := json.Unmarshal([]byte(tc.raw), &block); err != nil {
				t.Fatal(err)
			}
			if got := UserBlockPayloadFor(block); got != tc.want {
				t.Fatalf("UserBlockPayloadFor() = %#v, want %#v", got, tc.want)
			}
		})
	}
}
