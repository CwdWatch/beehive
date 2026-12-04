package web

import "testing"

func TestPlainName(t *testing.T) {
	for _, n := range []string{"x.txt", ".hidden"} {
		if !plainName(n) {
			t.Errorf("expected safe %q", n)
		}
	}
	for _, n := range []string{"", ".", "..", "../secret", "a\\b"} {
		if plainName(n) {
			t.Errorf("accepted unsafe %q", n)
		}
	}
}
