package ai

import "testing"

func TestShortHashMatchesRustVectors(t *testing.T) {
	for _, tc := range []struct{ input, want string }{{"", "k4n83c7h0j2b"}, {"abc", "y0biex7f9bbh"}, {"call_123|item_456", "9b5zes1cwdux1"}, {"toolcall:0", "1nlso9v7di2pi"}} {
		if got := ShortHash(tc.input); got != tc.want {
			t.Errorf("ShortHash(%q)=%q want %q", tc.input, got, tc.want)
		}
	}
}
