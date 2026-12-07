package daemon

import (
	"encoding/json"
	"testing"
)

// Rust SessionHeader uses Option<GitContext> with skip_serializing_if.
func TestSessionHeaderNullGitIsOmittedOnRewrite(t *testing.T) {
	var h SessionHeader
	if err := json.Unmarshal([]byte(`{"id":"source","timestamp":"stamp","cwd":"/scratch","git":null}`), &h); err != nil {
		t.Fatal(err)
	}
	got, err := SessionHeaderLine(h)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"type":"session","id":"source","timestamp":"stamp","cwd":"/scratch"}`
	if string(got) != want {
		t.Fatalf("header = %s, want %s", got, want)
	}
}
