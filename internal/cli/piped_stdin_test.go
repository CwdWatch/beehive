package cli

import "testing"

func TestResolveStdinIdleTimeoutMs(t *testing.T) {
	cases := []struct {
		raw     string
		present bool
		want    uint64
	}{{"", false, 250}, {"", true, 250}, {"0", true, 0}, {"60000", true, 30000}, {"junk", true, 250}, {"125", true, 125}}
	for _, tc := range cases {
		if got := ResolveStdinIdleTimeoutMs(tc.raw, tc.present); got != tc.want {
			t.Errorf("ResolveStdinIdleTimeoutMs(%q,%t)=%d want %d", tc.raw, tc.present, got, tc.want)
		}
	}
}
