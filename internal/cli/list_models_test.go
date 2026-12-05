package cli

import "testing"

func TestTokenCountMatchesModelCatalogFormatting(t *testing.T) {
	for _, tc := range []struct {
		n    int64
		want string
	}{{0, "0"}, {100, "100"}, {128000, "128K"}, {163840, "163.8K"}, {1000000, "1M"}, {1310720, "1.3M"}} {
		if got := tokenCount(tc.n); got != tc.want {
			t.Errorf("tokenCount(%d)=%q, want %q", tc.n, got, tc.want)
		}
	}
}
