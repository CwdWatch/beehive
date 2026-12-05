package types

import "testing"

func TestBuiltinSlashRegistryAliasesAndParsing(t *testing.T) {
	registry := BuiltinSlashCommandRegistry()
	if got, ok := registry.ResolveName("clear"); !ok || got != "new" {
		t.Fatalf("clear resolves to %q, %v", got, ok)
	}
	if registry.TakesArgument("clear") {
		t.Fatal("compat /clear alias takes arguments")
	}
	parsed, ok := registry.Parse("/side  question  ")
	if !ok || parsed.Name != "btw" || parsed.OriginalName != "side" || !parsed.IsAlias || parsed.Args != "question" {
		t.Fatalf("parsed=%+v ok=%v", parsed, ok)
	}
	if !registry.IsBuiltin("new") {
		t.Fatal("new command missing")
	}
	candidates := registry.SuggestionCandidates()
	if len(candidates) == 0 || candidates[0] != "settings" {
		t.Fatalf("candidate order starts with %v", candidates)
	}
}
