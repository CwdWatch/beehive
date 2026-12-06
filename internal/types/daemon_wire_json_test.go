package types

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestDaemonHelloOmitsNullOptionalFields(t *testing.T) {
	input := `{"type":"daemon_hello","socketPath":"/sock","protocol":{"name":"beehive.daemon","version":7},"schemaId":null,"runtime":null,"clientId":"c","serverCapabilities":[],"future":null}`
	want := `{"type":"daemon_hello","socketPath":"/sock","protocol":{"name":"beehive.daemon","version":7},"clientId":"c","serverCapabilities":[],"future":null}`
	var hello DaemonOutbound
	if err := json.Unmarshal([]byte(input), &hello); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(hello)
	if err != nil || string(got) != want {
		t.Fatalf("got %s, err %v; want %s", got, err, want)
	}
}

func TestDaemonCommandBareEnvelopeRoundTrip(t *testing.T) {
	for _, line := range []string{`{"type":"list","id":"c1","cwd":"/w","future":1}`, `{"type":"command","id":"e1","protocol":{"name":"beehive.daemon","version":7},"clientId":"cl","command":{"type":"prompt","activeSessionId":"s1","message":"hi","queueIfBusy":true,"extra":"kept"}}`} {
		var c DaemonCommandWire
		if e := json.Unmarshal([]byte(line), &c); e != nil {
			t.Fatal(e)
		}
		got, e := json.Marshal(c)
		if e != nil || !bytes.Equal(got, []byte(line)) {
			t.Fatalf("got %s err=%v", got, e)
		}
	}
}
func TestDaemonWorkerTaggedUnions(t *testing.T) {
	cases := []struct {
		in string
		v  any
	}{{`{"type":"peer_auth","grantId":"g","token":"t","workerInstanceId":"w","purpose":"worker"}`, &DaemonPeerCommand{}}, {`{"kind":"command","requestId":"r","commandType":"get_state","future":1}`, &DaemonWorkerFrameHeader{}}, {`{"type":"roster_heartbeat","future":1}`, &DaemonWorkerRosterOutbound{}}}
	for _, c := range cases {
		if e := json.Unmarshal([]byte(c.in), c.v); e != nil {
			t.Fatal(e)
		}
		got, e := json.Marshal(c.v)
		if e != nil {
			t.Fatal(e)
		}
		var a, b any
		_ = json.Unmarshal([]byte(c.in), &a)
		_ = json.Unmarshal(got, &b)
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		if !bytes.Equal(x, y) {
			t.Fatalf("roundtrip %s => %s", c.in, got)
		}
	}
}

func TestDaemonUnionRejectsUnknownTagsAndMissingRequiredFields(t *testing.T) {
	for _, line := range []string{`{"type":"future_command"}`, `{"type":"prompt","activeSessionId":"s"}`, `{"type":"command","id":"x","protocol":{"name":"beehive.daemon","version":7},"command":{"type":"prompt","activeSessionId":"s"}}`, `{"type":"worker_auth"}`} {
		var err error
		switch line {
		case `{"type":"worker_auth"}`:
			err = json.Unmarshal([]byte(line), &DaemonWorkerCommand{})
		default:
			err = json.Unmarshal([]byte(line), &DaemonCommand{})
		}
		if err == nil {
			t.Fatalf("accepted invalid union %s", line)
		}
	}
}

func TestDaemonEnvelopeProtocolZeroAndOptionalReset(t *testing.T) {
	var v DaemonCommandEnvelope
	for _, line := range []string{
		`{"type":"command","id":"","protocol":{"name":"","version":0},"clientId":"client","command":{"type":"list"}}`,
		`{"type":"command","id":"","protocol":{"name":"","version":0},"command":{"type":"list"}}`,
	} {
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			t.Fatal(err)
		}
	}
	if v.ClientID != nil {
		t.Fatalf("clientId not reset: %v", *v.ClientID)
	}
	for _, line := range []string{
		`{"type":"command","id":null,"protocol":{"name":"","version":0},"command":{"type":"list"}}`,
		`{"type":"command","id":"x","protocol":{"name":""},"command":{"type":"list"}}`,
		`{"type":"command","id":"x","protocol":{"name":"","version":null},"command":{"type":"list"}}`,
	} {
		if err := json.Unmarshal([]byte(line), &v); err == nil {
			t.Fatalf("accepted %s", line)
		}
	}
}
