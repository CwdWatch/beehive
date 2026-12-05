package ai

import "testing"

func TestApplyOpenCodeHeadersPreservesExplicitHeadersCaseInsensitively(t *testing.T) {
	session := "session-1"
	headers := [][2]string{{"user-agent", "custom"}}
	ApplyOpenCodeHeaders(&headers, "opencode-go", &session)
	want := [][2]string{{"user-agent", "custom"}, {"x-opencode-session", session}}
	if len(headers) != len(want) {
		t.Fatalf("headers = %#v, want %#v", headers, want)
	}
	for i := range want {
		if headers[i] != want[i] {
			t.Fatalf("headers = %#v, want %#v", headers, want)
		}
	}
}
