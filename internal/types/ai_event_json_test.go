package types

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestAssistantStreamEventSerdeUnion(t *testing.T) {
	partial := `{"api":"x","provider":"p","model":"m","content":[],"usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"stopReason":"stop","timestamp":1}`
	cases := []string{`{"partial":` + partial + `,"type":"start"}`, `{"partial":` + partial + `,"delta":"abc","contentIndex":0,"type":"text_delta"}`, `{"type":"done","reason":"stop","message":` + partial + `}`}
	for _, s := range cases {
		var e AssistantMessageEvent
		if err := json.Unmarshal([]byte(s), &e); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		var a, x any
		_ = json.Unmarshal([]byte(s), &a)
		_ = json.Unmarshal(b, &x)
		u, _ := json.Marshal(a)
		v, _ := json.Marshal(x)
		if !bytes.Equal(u, v) {
			t.Fatalf("%s => %s", s, b)
		}
	}
	if json.Unmarshal([]byte(`{"type":"future"}`), new(AssistantMessageEvent)) == nil {
		t.Fatal("accepted unknown event type")
	}
}
