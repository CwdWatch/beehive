package ai

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestUserBlockPayloadModeledAndRawPrecedence(t *testing.T) {
	cases := []struct {
		name, raw string
		want      UserBlockPayload
	}{
		{"empty raw text wins", `{"type":"unknown","text":"","data":"abc","mimeType":"image/png"}`, UserBlockPayload{Kind: "text"}},
		{"modeled image ignores text", `{"type":"image","text":"not text","data":"abc","mimeType":"image/png"}`, UserBlockPayload{Kind: "image", Data: "abc", MimeType: "image/png"}},
		{"modeled video ignores text", `{"type":"video","text":"not text","data":"abc","mimeType":"video/mp4"}`, UserBlockPayload{Kind: "video", Data: "abc", MimeType: "video/mp4"}},
		{"invalid video falls back to raw text", `{"type":"video","text":"fallback","data":null,"mimeType":"video/mp4"}`, UserBlockPayload{Kind: "text", Text: "fallback"}},
		{"nonstring raw text permits image", `{"text":false,"data":"abc","mimeType":"image/png"}`, UserBlockPayload{Kind: "image", Data: "abc", MimeType: "image/png"}},
		{"incomplete raw image is opaque", `{"data":"abc","mimeType":null}`, UserBlockPayload{Kind: "opaque", Opaque: `{"data":"abc","mimeType":null}`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var block types.UserContentBlock
			if err := json.Unmarshal([]byte(tc.raw), &block); err != nil {
				t.Fatal(err)
			}
			if got := UserBlockPayloadFor(block); got != tc.want {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}
