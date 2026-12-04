package ai

import "testing"

func TestMistralToolCallIDNormalizer(t *testing.T) {
	n := MistralToolCallIDNormalizer{}
	a := n.Normalize("123456789")
	if a != "123456789" || n.Normalize("123456789") != a {
		t.Fatal(a)
	}
	x := n.Normalize("not valid!")
	y := n.Normalize("not-valid")
	if len(x) != 9 || len(y) != 9 || x == y {
		t.Fatalf("%q %q", x, y)
	}
}
