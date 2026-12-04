package ai

import "testing"

func TestGoAwayTrackerAcrossChunkBoundaries(t *testing.T) {
	frame := func(typ byte, stream uint32, payload []byte) []byte {
		n := len(payload)
		out := []byte{byte(n >> 16), byte(n >> 8), byte(n), typ, 0, byte(stream >> 24), byte(stream >> 16), byte(stream >> 8), byte(stream)}
		return append(out, payload...)
	}
	wire := append(frame(1, 1, []byte{0x88}), frame(0, 1, make([]byte, 16))...)
	wire = append(wire, frame(7, 0, []byte{0, 0, 0, 1, 0, 0, 0, 1})...)
	var tracker goAwayTracker
	for len(wire) > 0 {
		n := min(7, len(wire))
		tracker.observe(wire[:n])
		wire = wire[n:]
	}
	if tracker.lastGoAwayCode == nil || *tracker.lastGoAwayCode != 1 {
		t.Fatalf("GOAWAY code = %v", tracker.lastGoAwayCode)
	}
}
