package daemon

import (
	"encoding/json"
	"testing"
)

func TestWorkerResponseFrameWireHeader(t *testing.T) {
	ok := true
	frame := WorkerResponseFrame{OutboundType: "response", RequestID: "req", OK: &ok, Payload: json.RawMessage(`{"result":1}`)}
	got, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"outboundType":"response","requestId":"req","ok":true}` {
		t.Fatalf("got %s", got)
	}
	decoded, err := WorkerEventPayload(frame.Payload)
	if err != nil || string(decoded) != string(frame.Payload) {
		t.Fatalf("payload %s, err %v", decoded, err)
	}
	if _, err := WorkerEventPayload([]byte("{")); err == nil {
		t.Fatal("malformed payload accepted")
	}
}
