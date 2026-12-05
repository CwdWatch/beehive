package types

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestDaemonWorkerHeaderTypedRoundTrip(t *testing.T) {
	in := []byte(`{"kind":"outbound","requestId":"r","outboundType":"session_event","activeSessionId":"s","payloadEncoding":"jsonl","snapshotPurpose":"attach","future":1}`)
	var header DaemonWorkerFrameHeader
	if err := json.Unmarshal(in, &header); err != nil {
		t.Fatal(err)
	}
	if header.Kind != "outbound" || header.RequestID == nil || *header.RequestID != "r" || header.OutboundType == nil {
		t.Fatalf("decoded header: %+v", header)
	}
	out, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	if json.Unmarshal(in, &a) != nil || json.Unmarshal(out, &b) != nil {
		t.Fatal("invalid round-trip json")
	}
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	if !bytes.Equal(ab, bb) {
		t.Fatalf("round trip lost fields: %s", out)
	}
}
