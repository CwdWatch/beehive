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

func TestParseKernelProtocolMetadataFixtures(t *testing.T) {
	id := "req-7"
	cases := []struct {
		line string
		want Event
	}{
		{`{"event":"result","id":"req-7","text":"42","extra":true}`, Event{Kind: "result", ID: &id, Text: "42", Data: []byte("null")}},
		{`{"event":"display","id":"req-7","data":{"mime":"text/plain","value":"hello"}}`, Event{Kind: "display", ID: &id, Data: []byte(`{"mime":"text/plain","value":"hello"}`)}},
		{`{"event":"error","id":"req-7","ename":"ValueError","evalue":"bad","traceback":["frame",3,"next"]}`, Event{Kind: "error", ID: &id, Data: []byte("null"), Ename: "ValueError", Evalue: "bad", Traceback: []string{"frame", "next"}}},
		{`{"event":"done","id":"req-7","status":"ok","saved":["x"],"bytes":12}`, Event{Kind: "done", ID: &id, Data: []byte("null"), Fields: []byte(`{"event":"done","id":"req-7","status":"ok","saved":["x"],"bytes":12}`)}},
	}
	for _, c := range cases {
		got, err := ParseEvent(c.line)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("ParseEvent(%s) = %#v, %v; want %#v", c.line, got, err, c.want)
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

func TestParseKernelErrorDefaultsToEmptyTraceback(t *testing.T) {
	for _, line := range []string{
		`{"event":"error"}`,
		`{"event":"error","traceback":null}`,
		`{"event":"error","traceback":[null,42]}`,
	} {
		got, err := ParseEvent(line)
		want := Event{Kind: "error", Data: []byte("null"), Ename: "Error", Traceback: []string{}}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("ParseEvent(%s) = %#v, %v; want %#v", line, got, err, want)
		}
	}
}

func TestParseKernelReadyIgnoresUnrelatedID(t *testing.T) {
	got, err := ParseEvent(`{"event":"ready","protocol":3,"id":"not-an-event-id"}`)
	want := Event{Kind: "ready", Protocol: 3, Data: []byte("null")}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("ready = %#v, %v; want %#v", got, err, want)
	}
}
