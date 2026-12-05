package telemetry

import "testing"

func TestVersionDefaultsToCompiledVersion(t *testing.T) {
	if got := Version(); got != compiledVersion {
		t.Fatalf("Version() = %q, want compiled version %q", got, compiledVersion)
	}
}
