package cli

import (
	"reflect"
	"testing"
)

func TestGlobalFlagRotationPreservesPromptAndVersionRuns(t *testing.T) {
	commands := map[string]bool{"status": true}
	for _, args := range [][]string{{"-p", "status"}, {"--version", "status"}} {
		got := RotateGlobalFlagsBeforeCommand(args, commands, nil)
		if !reflect.DeepEqual(got, args) {
			t.Fatalf("RotateGlobalFlagsBeforeCommand(%q) = %q", args, got)
		}
	}
}

func TestGlobalFlagRotationSkipsConsumedValues(t *testing.T) {
	args := []string{"--provider", "status", "status"}
	got := RotateGlobalFlagsBeforeCommand(args, map[string]bool{"status": true}, nil)
	want := []string{"status", "--provider", "status"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("RotateGlobalFlagsBeforeCommand(%q) = %q, want %q", args, got, want)
	}
}

func TestPublicHelpPreservesPromptAfterSeparator(t *testing.T) {
	t.Setenv(EnvAgentDir, t.TempDir())
	args := []string{"help", "--", "explain the tradeoff"}
	if got := handlePublicCommand(args); !reflect.DeepEqual(got, PublicCommandResult{Args: args}) {
		t.Fatalf("public command result = %+v, want prompt arguments %q", got, args)
	}
}

func TestExtractHelpCommandPathDistinguishesEmptyPath(t *testing.T) {
	got := ExtractHelpCommandPath([]string{"help", "--resume", "status"}, 1)
	if got == nil || len(got) != 0 {
		t.Fatalf("consumed resume selector should produce an empty path, got %#v", got)
	}
	if got := ExtractHelpCommandPath([]string{"help", "--offline", "status"}, 1); !reflect.DeepEqual(got, []string{"status"}) {
		t.Fatalf("help path = %#v", got)
	}
	for _, args := range [][]string{{"help", "--help"}, {"help", "--", "status"}} {
		if got := ExtractHelpCommandPath(args, 1); got != nil {
			t.Fatalf("ExtractHelpCommandPath(%q) = %#v, want none", args, got)
		}
	}
}
