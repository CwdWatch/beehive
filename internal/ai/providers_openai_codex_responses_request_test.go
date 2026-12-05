package ai

import (
	"runtime"
	"testing"
)

func TestCodexPlatformUserAgentMatchesRustTargetNames(t *testing.T) {
	for _, tc := range []struct {
		goos, goarch, want string
	}{
		{"darwin", "amd64", "beehive (macos; x86_64)"},
		{"linux", "arm64", "beehive (linux; aarch64)"},
		{"windows", "386", "beehive (windows; x86)"},
	} {
		if got := codexPlatformUserAgent(tc.goos, tc.goarch); got != tc.want {
			t.Errorf("codexPlatformUserAgent(%q, %q) = %q, want %q", tc.goos, tc.goarch, got, tc.want)
		}
	}
	want := codexPlatformUserAgent(runtime.GOOS, runtime.GOARCH)
	for _, headers := range [][]Header{
		BuildSSEHeaders(nil, nil, "account", "token", nil),
		BuildWebsocketHeaders(nil, nil, "account", "token", "request"),
	} {
		found := false
		for _, header := range headers {
			if header[0] == "User-Agent" {
				found = true
				if header[1] != want {
					t.Errorf("User-Agent = %q, want %q", header[1], want)
				}
			}
		}
		if !found {
			t.Error("User-Agent header missing")
		}
	}
}
