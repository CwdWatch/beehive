package cli

import (
	"os"
	"testing"
)

func TestResolveSocketPathPrecedence(t *testing.T) {
	t.Setenv(EnvDaemonSocket, "~/from-env.sock")
	flag := "~/from-flag.sock"
	if got := ResolveSocketPath(&flag); got != ExpandTildePath(flag) {
		t.Fatalf("flag precedence: got %q", got)
	}
	if got := ResolveSocketPath(nil); got != ExpandTildePath("~/from-env.sock") {
		t.Fatalf("environment precedence: got %q", got)
	}
	if err := os.Unsetenv(EnvDaemonSocket); err != nil {
		t.Fatal(err)
	}
	if got := ResolveSocketPath(nil); got != ResolveDaemonSocketPath(nil) {
		t.Fatalf("default socket: got %q", got)
	}
}
