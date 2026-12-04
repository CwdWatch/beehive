package ai

import "testing"

func TestNormalizeAnthropicToolCallID(t *testing.T) {
	if got := normalizeAnthropicToolCallID("abc:汉"); got != "abc__" {
		t.Fatal(got)
	}
	if got := normalizeAnthropicToolCallID("a" + string(make([]byte, 0))); got != "a" {
		t.Fatal(got)
	}
}
