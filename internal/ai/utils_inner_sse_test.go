package ai

import "testing"

func TestSseDecoderChunkedLinesAndMultilineData(t *testing.T) {
	d := NewSseDecoder()
	if got := d.PushText("event: message\n"); len(got) != 0 {
		t.Fatal(got)
	}
	if got := d.PushText("data: first\rdata: second\r\n\r\n"); len(got) != 1 || got[0].Event == nil || *got[0].Event != "message" || got[0].Data != "first\nsecond" || len(got[0].Raw) != 3 {
		t.Fatalf("got %#v", got)
	}
}
func TestSseDecoderFinishesFinalEvent(t *testing.T) {
	d := NewSseDecoder()
	d.PushText("data: final")
	got := d.Finish()
	if len(got) != 1 || got[0].Data != "final" {
		t.Fatalf("got %#v", got)
	}
}
