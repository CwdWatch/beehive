package daemon

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestResolveChildCWDAbsolutePath(t *testing.T) {
	base := t.TempDir()
	requested := t.TempDir()
	got, err := ResolveChildCWD(base, requested, "rlm.spawn")
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(requested)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("ResolveChildCWD() = %q, want %q", got, want)
	}
}

func TestChildModelInheritanceAfterSetModel(t *testing.T) {
	children := NewSupervisorChildSessions(nil, "", "", "")
	children.SetIdentity(ParentIdentity{RLMMaxDepth: DefaultRLMMaxDepth})
	children.SetModel("provider/first")
	children.SetModel("provider/second")
	got, err := ResolveChildModelUnchecked(nil, nil, children.Identity().Model, "subagent")
	if err != nil || got != "provider/second" {
		t.Fatalf("inherited model = %q, error = %v", got, err)
	}
}

func TestResolveChildModelResolvesShortNameWithinPolicy(t *testing.T) {
	registry := core.NewModelRegistry([]types.Model{
		{Provider: "first", ID: "alpha", Name: "First Alpha"},
		{Provider: "second", ID: "alpha", Name: "Second Alpha"},
	}, []string{"first", "second"})
	requested := "alpha"
	allowlist := SessionModelOverride([]string{"second/alpha"}, true)

	got, err := ResolveChildModel(registry, &requested, nil, "subagent", allowlist)
	if err != nil {
		t.Fatal(err)
	}
	if got != "second/alpha" {
		t.Fatalf("ResolveChildModel() = %q, want %q", got, "second/alpha")
	}
}

func TestResolveChildModelRejectsBlockedExactSelectorWithChoices(t *testing.T) {
	registry := core.NewModelRegistry([]types.Model{
		{Provider: "first", ID: "alpha", Name: "First Alpha"},
		{Provider: "second", ID: "beta", Name: "Second Beta"},
	}, []string{"first", "second"})
	requested := "first/alpha"
	allowlist := SessionModelOverride([]string{"second/beta"}, true)

	_, err := ResolveChildModel(registry, &requested, nil, "subagent", allowlist)
	if err == nil || !strings.Contains(err.Error(), "Allowed models: second/beta.") {
		t.Fatalf("ResolveChildModel() error = %v, want blocked selector and allowed-model hint", err)
	}
}

func TestAssertThinkingSupportedRejectsUnsupportedCatalogLevel(t *testing.T) {
	registry := core.NewModelRegistry([]types.Model{{Provider: "test", ID: "reasoning", Name: "Reasoning", Reasoning: true}}, []string{"test"})
	level := "max"
	if err := AssertThinkingSupported(registry, &level, "test/reasoning"); err == nil || !strings.Contains(err.Error(), "supported levels:") {
		t.Fatalf("AssertThinkingSupported() error = %v, want unsupported-level details", err)
	}
}
