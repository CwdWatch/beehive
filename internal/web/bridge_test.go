package web

import (
	"bytes"
	"testing"
)

func TestWebSocketFrameRoundTrip(t *testing.T) {
	var b bytes.Buffer
	payload := []byte(`{"type":"hello"}`)
	if err := writeFrame(&b, 1, payload); err != nil {
		t.Fatal(err)
	}
	op, got, err := readFrame(&b)
	if err != nil {
		t.Fatal(err)
	}
	if op != 1 || !bytes.Equal(got, payload) {
		t.Fatalf("got opcode %d payload %q", op, got)
	}
}
