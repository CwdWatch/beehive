package cli

import "testing"

func TestAttachRejectsHeadlessModeBeforeRuntime(t *testing.T) {
	t.Setenv(EnvAgentDir, t.TempDir())
	_, err := mainImplWithRuntime([]string{"attach", "agent", "--mode", "json"}, nil)
	if err == nil || err.Error() != "attach requires an interactive terminal" {
		t.Fatalf("unexpected error: %v", err)
	}
}
