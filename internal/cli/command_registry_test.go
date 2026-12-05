package cli

import "testing"

func TestCommandRegistrySuggestionThresholds(t *testing.T) {
	if got := FindCommandSuggestion("schedul", []string{"schedule", "list"}); got != "schedule" {
		t.Fatal(got)
	}
	if got := FindCommandSuggestion("tmp", []string{"mcp"}); got != "" {
		t.Fatal(got)
	}
	if got := FindCommandSuggestion("bogus", []string{"list"}); got != "" {
		t.Fatal(got)
	}
}
func TestHelpCommandRequestRecognition(t *testing.T) {
	for _, p := range [][]string{{"schedule", "bogus"}, {}, {"daemon"}} {
		if !IsHelpCommandRequest(p) {
			t.Errorf("not recognized: %v", p)
		}
	}
	if !IsHelpCommandRequest([]string{"schedul"}) {
		t.Fatal("a close top-level command typo should show command help")
	}
	if IsHelpCommandRequest([]string{"bogus"}) {
		t.Fatal("unknown top-level command should not show command help")
	}
}
func TestCommandRegistryPathMatchingUsesSegments(t *testing.T) {
	if GetCommandSpec([]string{"schedule add"}) != nil {
		t.Fatal("a single segment containing spaces must not match a multi-segment command")
	}
	if GetCommandSpec([]string{"schedule", "add"}) == nil {
		t.Fatal("exact command path did not match")
	}
}
func TestCommandRegistryMetadataAndFormatting(t *testing.T) {
	spec := GetCommandSpec([]string{"schedule", "add"})
	if spec == nil || spec.Usage != "schedule add <agent> <schedule> -- <message>" || len(spec.Examples) != 1 {
		t.Fatalf("spec: %#v", spec)
	}
	text := FormatCommandHelp([]string{"schedule"})
	for _, want := range []string{"schedule list", "schedule add", "schedule cancel"} {
		if !contains(text, want) {
			t.Fatalf("help missing %q: %s", want, text)
		}
	}
	if !contains(FormatTopLevelHelp(), "\n\nCommands:\n") {
		t.Fatal("top-level help must separate options from commands with a blank line")
	}
}
func contains(s, part string) bool {
	for i := 0; i+len(part) <= len(s); i++ {
		if s[i:i+len(part)] == part {
			return true
		}
	}
	return false
}
