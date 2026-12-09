package ai

import "testing"

func TestSSESplitCRLFDoesNotEndEvent(t *testing.T) {
	d := NewSseDecoder()
	var got []ServerSentEvent
	for _, chunk := range []string{"event: delta\r", "\ndata: hello\r", "\n\r", "\n"} {
		got = append(got, d.PushText(chunk)...)
	}
	got = append(got, d.Finish()...)
	if len(got) != 1 || got[0].Event == nil || *got[0].Event != "delta" || got[0].Data != "hello" {
		t.Fatalf("events = %#v", got)
	}
}
