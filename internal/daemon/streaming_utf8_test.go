package daemon

import "testing"

func TestStreamingUTF8AcrossChunks(t *testing.T) {
	var d StreamingUtf8
	got := d.DecodeChunk([]byte{0xe2, 0x82})
	if got != "" {
		t.Fatal(got)
	}
	got = d.DecodeChunk([]byte{0xac})
	got += d.Flush()
	if got != "€" {
		t.Fatal(got)
	}
}
func TestStreamingUTF8FlushesTruncatedRune(t *testing.T) {
	var d StreamingUtf8
	_ = d.DecodeChunk([]byte{0xe2})
	if got := d.Flush(); got != "�" {
		t.Fatalf("%q", got)
	}
}
