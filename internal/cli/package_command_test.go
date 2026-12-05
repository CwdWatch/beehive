package cli

import "testing"

func TestParsePackageUpdateRejectsCompetingSources(t *testing.T) {
	_, options, ok := parsePackageCommand([]string{"update", "--extension", "npm:one", "npm:two"})
	if !ok || options.conflictingOptions == nil || *options.conflictingOptions != "--extension cannot be combined with a positional source" {
		t.Fatalf("unexpected parsed update options: %#v", options)
	}
}
