package core

import (
	"reflect"
	"strings"
	"testing"
)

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

func TestParseKernelProtocolNullValues(t *testing.T) {
	for _, kind := range []string{"result", "host_request", "done"} {
		if _, err := ParseEvent(`{"event":"` + kind + `","id":null}`); err == nil {
			t.Fatalf("%s accepted null id", kind)
		}
	}
	ready, err := ParseEvent(`{"event":"ready","protocol":null}`)
	if err != nil || ready.Protocol != -1 {
		t.Fatalf("ready = %#v, %v", ready, err)
	}
	event, err := ParseEvent(`{"event":"error","id":null,"ename":null,"traceback":[null,"frame",42]}`)
	if err != nil || event.ID != nil || event.Ename != "Error" || !reflect.DeepEqual(event.Traceback, []string{"frame"}) {
		t.Fatalf("error = %#v, %v", event, err)
	}
	_, err = ParseEvent(`[1,2]`)
	if err == nil || !strings.HasPrefix(err.Error(), "non-object protocol line:") {
		t.Fatalf("array error = %v", err)
	}
}
