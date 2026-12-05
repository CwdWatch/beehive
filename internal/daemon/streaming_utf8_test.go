package daemon

import "testing"

func TestStreamingUtf8MatchesLossyWholeInputAcrossEverySplit(t *testing.T) {
	cases := []struct {
		input []byte
		want  string
	}{
		{[]byte("a\xed\xa0\x80\xe0\x80\xafb"), "a������b"},
		{[]byte("€😀"), "€😀"},
		{[]byte("x\xe2\x82"), "x�"},
		// Invalid lead bytes and invalid continuations must be replaced one
		// byte at a time, even when a chunk boundary falls inside the sequence.
		{[]byte("\xff\xc2A\xe2\x28\xa1"), "��A�(�"},
		{[]byte("\xf0\x90\x80A"), "���A"},
	}
	for _, tc := range cases {
		for split := 0; split <= len(tc.input); split++ {
			var d StreamingUtf8
			got := d.DecodeChunk(tc.input[:split]) + d.DecodeChunk(tc.input[split:]) + d.Flush()
			if got != tc.want {
				t.Fatalf("input % x split %d: got=%q want=%q", tc.input, split, got, tc.want)
			}
		}
	}
}

func TestStreamingUtf8FlushAndReuse(t *testing.T) {
	var d StreamingUtf8
	if got := d.DecodeChunk([]byte("x\xe2\x82")); got != "x" {
		t.Fatalf("prefix=%q", got)
	}
	if got := d.Flush(); got != "�" {
		t.Fatalf("flush=%q", got)
	}
	if got := d.Flush(); got != "" {
		t.Fatalf("second flush=%q", got)
	}
	if got := d.DecodeChunk([]byte("ok")) + d.Flush(); got != "ok" {
		t.Fatalf("reuse=%q", got)
	}
}
