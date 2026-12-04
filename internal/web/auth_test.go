package web

import "testing"

func TestConstantTimeEqual(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{{"token", "token", true}, {"token", "other", false}, {"x", "xx", false}} {
		if got := constantTimeEqual(tc.a, tc.b); got != tc.want {
			t.Fatalf("constantTimeEqual(%q,%q)=%v", tc.a, tc.b, got)
		}
	}
}
