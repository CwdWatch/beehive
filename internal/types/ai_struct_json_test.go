package types

import (
	"encoding/json"
	"testing"
)

func TestAIRequiredFieldsAndTaggedUnknownFields(t *testing.T) {
	for _, raw := range []string{`null`, `{}`, `{"role":"user","content":null,"timestamp":1}`} {
		var message Message
		if err := json.Unmarshal([]byte(raw), &message); err == nil {
			t.Fatalf("accepted invalid message %s", raw)
		}
	}
	raw := `{"role":"assistant","content":[{"type":"text","text":"before","futureBlock":7}],"api":"api","provider":"provider","model":"model","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"stopReason":"stop","timestamp":1,"futureMessage":{"x":true}}`
	var message Message
	if err := json.Unmarshal([]byte(raw), &message); err != nil {
		t.Fatal(err)
	}
	message.Assistant.Content[0].Text.Text = "after"
	encoded, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err = json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if len(got["futureMessage"]) == 0 {
		t.Fatalf("unknown message field lost: %s", encoded)
	}
	var blocks []map[string]json.RawMessage
	if err = json.Unmarshal(got["content"], &blocks); err != nil {
		t.Fatal(err)
	}
	if string(blocks[0]["text"]) != `"after"` || string(blocks[0]["futureBlock"]) != `7` {
		t.Fatalf("content was not updated/preserved: %s", got["content"])
	}
}

func TestAIOptionAndEmptyCollectionWireShapes(t *testing.T) {
	context := Context{Tools: []Tool{}}
	encoded, err := json.Marshal(context)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err = json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if string(got["tools"]) != `[]` || string(got["messages"]) != `[]` {
		t.Fatalf("empty context collections not represented: %s", encoded)
	}
	model := Model{ThinkingLevelMap: map[ModelThinkingLevel]*string{}, Headers: map[string]string{}}
	encoded, err = json.Marshal(model)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if string(got["thinkingLevelMap"]) != `{}` || string(got["headers"]) != `{}` || string(got["input"]) != `[]` {
		t.Fatalf("empty optional/required model values not represented: %s", encoded)
	}
}

func TestUserContentRejectsNullAndNonUnionShapes(t *testing.T) {
	for _, raw := range []string{`null`, `true`, `{}`, `42`} {
		var content UserContent
		if err := json.Unmarshal([]byte(raw), &content); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
