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
	}
	for _, tc := range cases {
		var whole StreamingUtf8
		if got := whole.DecodeChunk(tc.input) + whole.Flush(); got != tc.want {
			t.Fatalf("whole: got=%q want=%q", got, tc.want)
		}
		for split := 0; split <= len(tc.input); split++ {
			var d StreamingUtf8
			got := d.DecodeChunk(tc.input[:split]) + d.DecodeChunk(tc.input[split:]) + d.Flush()
			if got != tc.want {
				t.Fatalf("split %d: got=%q want=%q", split, got, tc.want)
			}
		}
	}
	var d StreamingUtf8
	if got := d.DecodeChunk([]byte("x\xe2\x82")); got != "x" {
		t.Fatalf("prefix=%q", got)
	}
	if got := d.Flush(); got != "�" {
		t.Fatalf("flush=%q", got)
	}
}
