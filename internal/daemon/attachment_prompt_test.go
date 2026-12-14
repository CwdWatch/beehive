package daemon

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

func TestRPCCommandImagesKeepsAudioAndFileAttachments(t *testing.T) {
	payload := map[string]any{"images": []any{
		map[string]any{"type": "file", "data": "UERG", "mimeType": "application/pdf", "name": "a.pdf"},
		map[string]any{"type": "audio", "data": "UklG", "mimeType": "audio/wav"},
		map[string]any{"type": "video", "data": "x", "mimeType": "video/mp4"},
	}}
	want := []agent.ImageContent{
		{Type: "file", Data: "UERG", MimeType: "application/pdf", Name: "a.pdf"},
		{Type: "audio", Data: "UklG", MimeType: "audio/wav"},
	}
	if got := RPCCommandImages(payload); !reflect.DeepEqual(got, want) {
		t.Fatalf("%#v", got)
	}
}

func TestParsePromptImagesKeepsAudioAndFileAttachments(t *testing.T) {
	got := parsePromptImages(json.RawMessage(`{"images":[{"type":"image","data":"a","mimeType":"image/png"},{"type":"file","data":"b","mimeType":"application/pdf","name":"a.pdf"},{"type":"audio","data":"c","mimeType":"audio/wav"}]}`))
	want := []PromptImage{{Data: "a", MIMEType: "image/png"}, {Type: "file", Data: "b", MIMEType: "application/pdf", Name: "a.pdf"}, {Type: "audio", Data: "c", MIMEType: "audio/wav"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%#v", got)
	}
}

func TestRawCarriesImageIgnoresAttachmentDocumentsAndAudio(t *testing.T) {
	doc := json.RawMessage(`{"type":"file","data":"b","mimeType":"application/pdf"}`)
	img := json.RawMessage(`{"data":"a","mimeType":"image/png"}`)
	if rawCarriesImage([]json.RawMessage{doc}) || !rawCarriesImage([]json.RawMessage{doc, img}) {
		t.Fatal("image routing must trigger only for images")
	}
}

func TestUserPromptMessagePersistsAttachmentBlocks(t *testing.T) {
	msg := core.UserPromptMessage("see", []agent.ImageContent{{Type: "file", Data: "UERG", MimeType: "application/pdf", Name: "a.pdf"}, {Type: "audio", Data: "UklG", MimeType: "audio/wav"}, {Data: "iVBO", MimeType: "image/png"}})
	var parts []map[string]any
	if err := json.Unmarshal(msg.Content, &parts); err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{
		{"type": "text", "text": "see"},
		{"type": "file", "data": "UERG", "mimeType": "application/pdf", "name": "a.pdf"},
		{"type": "audio", "data": "UklG", "mimeType": "audio/wav"},
		{"type": "image", "data": "iVBO", "mimeType": "image/png"},
	}
	if !reflect.DeepEqual(parts, want) {
		t.Fatalf("%#v", parts)
	}
}
