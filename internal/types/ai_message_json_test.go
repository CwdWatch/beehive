package types

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestAIMessageTaggedAndUntaggedRoundTrip(t *testing.T) {
	for _, s := range []string{`{"role":"user","content":"hello","timestamp":7}`, `{"role":"assistant","content":[{"type":"text","text":"ok"}],"api":"x","provider":"p","model":"m","usage":{"input":1,"output":2,"cacheRead":0,"cacheWrite":0,"totalTokens":3,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"stopReason":"stop","timestamp":7}`} {
		var m Message
		if e := json.Unmarshal([]byte(s), &m); e != nil {
			t.Fatal(e)
		}
		b, e := json.Marshal(m)
		if e != nil {
			t.Fatal(e)
		}
		var a1, a2 any
		_ = json.Unmarshal([]byte(s), &a1)
		_ = json.Unmarshal(b, &a2)
		x, _ := json.Marshal(a1)
		y, _ := json.Marshal(a2)
		if !bytes.Equal(x, y) {
			t.Fatalf("%s != %s", y, x)
		}
	}
}

// Rust serializes known user blocks through serde_json::Value, appending the type
// tag after the modeled and flattened fields; unknown values retain their order.
func TestUserContentBlockRustSerializationOrder(t *testing.T) {
	cases := []struct {
		name, input, want string
	}{
		{"text", `{"type":"text","extra":1,"textSignature":"sig","text":"hi"}`, `{"text":"hi","textSignature":"sig","extra":1,"type":"text"}`},
		{"image", `{"type":"image","extra":1,"mimeType":"image/png","data":"abc"}`, `{"data":"abc","mimeType":"image/png","extra":1,"type":"image"}`},
		{"video", `{"type":"video","extra":1,"mimeType":"video/mp4","data":"abc"}`, `{"data":"abc","mimeType":"video/mp4","extra":1,"type":"video"}`},
		{"unknown", `{"type":"future","z":1,"a":2}`, `{"type":"future","z":1,"a":2}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var block UserContentBlock
			if err := json.Unmarshal([]byte(tc.input), &block); err != nil {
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

func TestUserContentAcceptsStringAndBlocks(t *testing.T) {
	for _, s := range []string{`"hello"`, `[{"type":"text","text":"hello"},{"type":"future","v":1}]`} {
		var c UserContent
		if e := json.Unmarshal([]byte(s), &c); e != nil {
			t.Fatal(e)
		}
		if _, e := json.Marshal(c); e != nil {
			t.Fatal(e)
		}
	}
}

func TestAIFlattenedContentFieldsRoundTrip(t *testing.T) {
	cases := []string{`{"type":"text","text":"hi","future":{"a":1}}`, `{"type":"thinking","thinking":"why","redacted":true,"future":2}`, `{"type":"toolCall","id":"c1","name":"lookup","arguments":{"q":"x"},"future":3}`}
	for _, s := range cases {
		var v AssistantContentBlock
		if e := json.Unmarshal([]byte(s), &v); e != nil {
			t.Fatal(e)
		}
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		var before, after any
		_ = json.Unmarshal([]byte(s), &before)
		_ = json.Unmarshal(b, &after)
		x, _ := json.Marshal(before)
		y, _ := json.Marshal(after)
		if !bytes.Equal(x, y) {
			t.Fatalf("%s => %s", s, b)
		}
	}
}
