package daemon

import (
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

func TestRPCParseLineUsesShapeErrorForValidNonObjectJSON(t *testing.T) {
	got := RPCParseLine(`[1,2]`)
	if got.ParseError == nil || got.ParseError["error"] != "Invalid command: expected an object with a string type" {
		t.Fatalf("parse result = %#v", got)
	}
}

func TestRPCCommandImagesAndStreamingBehavior(t *testing.T) {
	payload := map[string]any{"images": []any{
		map[string]any{"type": "image", "data": "encoded", "mimeType": "image/png"},
		map[string]any{"type": "image", "data": "missing mime"},
		map[string]any{"type": "text", "data": "ignored", "mimeType": "image/png"},
	}}
	if got, want := RPCCommandImages(payload), []agent.ImageContent{{Data: "encoded", MimeType: "image/png"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("images=%#v want=%#v", got, want)
	}
	payload["streamingBehavior"] = "followUp"
	if got := RPCCommandStreamingBehavior(payload); got == nil || *got != core.StreamingFollowUp {
		t.Fatalf("behavior=%v", got)
	}
	payload["streamingBehavior"] = "latest"
	if got := RPCCommandStreamingBehavior(payload); got != nil {
		t.Fatalf("unsupported behavior=%v", *got)
	}
}
