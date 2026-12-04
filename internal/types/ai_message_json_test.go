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
