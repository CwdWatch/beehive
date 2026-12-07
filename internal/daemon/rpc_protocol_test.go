package daemon

import (
	"encoding/json"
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

func TestRPCParseLinePreservesPayloadNumbers(t *testing.T) {
	parsed := RPCParseLine(`{"type":"mutate_queued_message","index":9007199254740993,"mutation":{"direction":-1,"values":[9007199254740995]}}`)
	if parsed.Command == nil {
		t.Fatalf("parse result = %#v", parsed)
	}
	want := map[string]any{
		"type": "mutate_queued_message", "index": json.Number("9007199254740993"),
		"mutation": map[string]any{"direction": json.Number("-1"), "values": []any{json.Number("9007199254740995")}},
	}
	if !reflect.DeepEqual(parsed.Command.Payload, want) {
		t.Fatalf("payload = %#v, want %#v", parsed.Command.Payload, want)
	}
}

func TestRPCResponseEchoesLargeNumericIDs(t *testing.T) {
	parsed := RPCParseLine(`{"id":{"sequence":9007199254740993},"type":"test"}`)
	if parsed.Command == nil {
		t.Fatalf("parse result = %#v", parsed)
	}
	command := parsed.Command
	response, err := json.Marshal(RPCSuccess(command.ID, command.HasID, command.Command, RPCResponseData{}))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"command":"test","id":{"sequence":9007199254740993},"success":true,"type":"response"}`
	if string(response) != want {
		t.Fatalf("response = %s, want %s", response, want)
	}
}

func TestRPCResponseNormalizesEscapedStringID(t *testing.T) {
	parsed := RPCParseLine(`{"id":"\u0061","type":"test"}`)
	if parsed.Command == nil {
		t.Fatalf("parse result = %#v", parsed)
	}
	command := parsed.Command
	response, err := json.Marshal(RPCSuccess(command.ID, command.HasID, command.Command, RPCResponseData{}))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"command":"test","id":"a","success":true,"type":"response"}`
	if string(response) != want {
		t.Fatalf("response = %s, want %s", response, want)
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
