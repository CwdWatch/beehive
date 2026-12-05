package core

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/text/unicode/norm"
)

func TestPathExpansionAndResolution(t *testing.T) {
	h := "/home/u"
	cases := map[string]string{"~": "/home/u", "~/sub/x": "/home/u/sub/x", "@~/f": "/home/u/f"}
	for in, want := range cases {
		if got := expandPathPlatform(in, &h); got != want {
			t.Fatalf("%s: got %s want %s", in, got, want)
		}
	}
	for _, tc := range []struct{ base, path, want string }{
		{"/a/b", "c/../d", "/a/b/d"},
		{"/a/b", "/x", "/x"},
		{"/a/b", "./x", "/a/b/x"},
		{"/a/b", "../x", "/a/x"},
		{"/a/b", "..//x", "/a/x"},
	} {
		if got := NodePathResolve(tc.base, tc.path); got != tc.want {
			t.Fatalf("NodePathResolve(%q, %q) = %q, want %q", tc.base, tc.path, got, tc.want)
		}
	}
}

func TestResolveReadPathAlternateFilenameSpellings(t *testing.T) {
	cases := []struct {
		name, requested, existing string
	}{
		{"macOS screenshot time", "image 9 aM.png", "image 9 AM.png"},
		{"canonical decomposition", "café.txt", norm.NFD.String("café.txt")},
		{"curly apostrophe", "it's.txt", "it’s.txt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			want := filepath.Join(dir, tc.existing)
			if err := os.WriteFile(want, nil, 0600); err != nil {
				t.Fatal(err)
			}
			got := ResolveReadPath(filepath.Join(dir, tc.requested), dir)
			if got != want {
				t.Fatalf("ResolveReadPath() = %q, want %q", got, want)
			}
		})
	}
}
