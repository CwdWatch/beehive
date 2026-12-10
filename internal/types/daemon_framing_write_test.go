package types

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestPrivateFrameWriteRoundTrip(t *testing.T) {
	header := json.RawMessage(`{"kind":"test","n":1}`)
	payload := bytes.Repeat([]byte{0x7f}, 1024)
	limits := DefaultPrivateFrameLimits
	var whole bytes.Buffer
	if err := WriteFrame(&whole, header, payload, limits); err != nil {
		t.Fatal(err)
	}
	decoder := NewPrivateFrameDecoder(limits)
	frames, err := decoder.Push(whole.Bytes())
	if err != nil || len(frames) != 1 {
		t.Fatalf("decode frames=%d err=%v", len(frames), err)
	}
	if !bytes.Equal(frames[0].Payload, payload) {
		t.Fatal("payload changed")
	}
}
