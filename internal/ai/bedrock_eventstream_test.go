package ai

import (
	"encoding/binary"
	"testing"
)

func testEventFrame(typ string, payload []byte) []byte {
	var h []byte
	add := func(k, v string) {
		h = append(h, byte(len(k)))
		h = append(h, k...)
		h = append(h, 7, byte(len(v)>>8), byte(len(v)))
		h = append(h, v...)
	}
	add(":event-type", typ)
	body := append(h, payload...)
	n := 12 + len(body) + 4
	out := make([]byte, 12)
	binary.BigEndian.PutUint32(out, uint32(n))
	binary.BigEndian.PutUint32(out[4:], uint32(len(h)))
	binary.BigEndian.PutUint32(out[8:], crc32AWS(out[:8]))
	out = append(out, body...)
	var tail [4]byte
	binary.BigEndian.PutUint32(tail[:], crc32AWS(out))
	return append(out, tail[:]...)
}
func TestEventStreamDecodesSplitFrame(t *testing.T) {
	f := testEventFrame("metadata", []byte(`{}`))
	d := NewEventStreamDecoder()
	if got := d.Push(f[:7]); len(got) != 0 {
		t.Fatal(got)
	}
	got := d.Push(f[7:])
	if len(got) != 1 || got[0].EventType == nil || *got[0].EventType != "metadata" || string(got[0].Payload) != "{}" {
		t.Fatalf("%+v", got)
	}
}
func TestEventStreamCRC(t *testing.T) {
	if got := crc32AWS([]byte("123456789")); got != 0xcbf43926 {
		t.Fatalf("%x", got)
	}
}
