package core

import "testing"

func TestPathExpansionAndResolution(t *testing.T) {
	h := "/home/u"
	cases := map[string]string{"~": "/home/u", "~/sub/x": "/home/u/sub/x", "@~/f": "/home/u/f"}
	for in, want := range cases {
		if got := expandPathPlatform(in, &h); got != want {
			t.Fatalf("%s: got %s want %s", in, got, want)
		}
	}
	if got := NodePathResolve("/a/b", "c/../d"); got != "/a/b/d" {
		t.Fatal(got)
	}
}
