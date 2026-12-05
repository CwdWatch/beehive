package telemetry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildChannel(t *testing.T) {
	cases := []struct {
		debug         bool
		version, want string
	}{
		{true, "1.2.3", "development"}, {false, "unknown", "development"}, {false, "0.0.0", "development"}, {false, "1.2.3-beta.1", "prerelease"}, {false, "1.2.3", "release"},
	}
	for _, c := range cases {
		if got := buildChannel(c.debug, c.version); got != c.want {
			t.Errorf("buildChannel(%v,%q)=%q, want %q", c.debug, c.version, got, c.want)
		}
	}
}
func TestLibcDetection(t *testing.T) {
	for _, c := range []struct{ os, env, want string }{{"linux", "musl", "musl"}, {"linux", "gnu", "glibc"}, {"darwin", "musl", "none"}} {
		if got := detectLibc(c.os, c.env); got != c.want {
			t.Errorf("detectLibc(%q,%q)=%q", c.os, c.env, got)
		}
	}
}
func TestInferLibcTargetEnv(t *testing.T) {
	cases := []struct {
		maps, interpreter string
		alpine            bool
		want              string
	}{
		{"/lib/x86_64-linux-gnu/libc.so.6", "", false, "gnu"},
		{"", "/lib/ld-musl-x86_64.so.1", false, "musl"},
		{"", "", true, "musl"},
		{"", "", false, "gnu"},
	}
	for _, test := range cases {
		if got := inferLibcTargetEnv(test.maps, test.interpreter, test.alpine); got != test.want {
			t.Errorf("inferLibcTargetEnv(%q, %q, %v) = %q, want %q", test.maps, test.interpreter, test.alpine, got, test.want)
		}
	}
}

func TestPrefixReadsToLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data")
	want := strings.Repeat("x", 10000)
	if err := os.WriteFile(path, []byte(want), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := readPrefix(path, 10000)
	if err != nil || got != want {
		t.Fatalf("readPrefix len=%d err=%v", len(got), err)
	}
}
func TestVersionAndBannerFallbacks(t *testing.T) {
	got := sanitizeVersion(strings.Repeat("é", maxVersionLength+2))
	if got != strings.Repeat("é", maxVersionLength) {
		t.Fatalf("unicode truncation = %q", got)
	}
	if got := glibcBannerVersion([]byte("release version ...")); got != unknown {
		t.Fatalf("malformed banner = %q", got)
	}
	if got := glibcBannerVersion([]byte("no banner")); got != unknown {
		t.Fatalf("missing banner = %q", got)
	}
}
