package core

import "testing"

func TestParseFrontmatterHandlesBOMCRLFAndEmptyBlock(t *testing.T) {
	m, b, e := ParseFrontmatter("\ufeff---\r\nname: one\r\n---\r\nBody")
	if e != nil || m["name"] != "one" || b != "Body" {
		t.Fatalf("got %#v %q %v", m, b, e)
	}
	original := "---\n---\nbody"
	m, b, e = ParseFrontmatter(original)
	if e != nil || len(m) != 0 || b != original {
		t.Fatalf("empty block got %#v %q %v", m, b, e)
	}
}
