package core

import "testing"

func TestParseKernelProtocolEventFrames(t *testing.T) {
	cases := []struct {
		line, kind, id string
		ok             bool
	}{{`{"event":"ready","protocol":3}`, "ready", "", true}, {`{"event":"stdout","text":"x"}`, "stdout", "", true}, {`{"event":"result"}`, "", "", false}, {`{"event":"host_request","id":"h","data":{"x":1}}`, "host_request", "h", true}, {`{"event":"done","id":"d","status":"ok"}`, "done", "d", true}, {`{"event":"other"}`, "", "", false}}
	for _, c := range cases {
		e, err := ParseEvent(c.line)
		if (err == nil) != c.ok {
			t.Fatalf("ParseEvent(%s) error=%v", c.line, err)
		}
		if c.ok && (e.Kind != c.kind || (e.ID != nil && *e.ID != c.id)) {
			t.Fatalf("ParseEvent(%s) = %#v", c.line, e)
		}
	}
}
