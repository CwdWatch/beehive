package core

import "testing"

func TestModelAllowedMatchesExactAndBareSelectorsCaseInsensitively(t *testing.T) {
	selector := "test-provider/internal/glm-5.3-fast"
	for _, pattern := range []string{selector, "Test-Provider/Internal/GLM-5.3-Fast", "internal/glm-5.3-fast"} {
		if !ModelAllowed(selector, []string{pattern}) {
			t.Errorf("ModelAllowed(%q, [%q]) = false", selector, pattern)
		}
	}
	for _, pattern := range []string{"glm-5.3-fast", "test-provider/internal/glm-5.3-turbo"} {
		if ModelAllowed(selector, []string{pattern}) {
			t.Errorf("ModelAllowed(%q, [%q]) = true", selector, pattern)
		}
	}
}

func TestModelAllowedGlobMatchesAcrossSelectorSlashes(t *testing.T) {
	selector := "test-provider/internal/glm-5.3-fast"
	for _, pattern := range []string{"test-provider/*", "test-provider/internal/*", "internal/*", "Test-Provider/*"} {
		if !ModelAllowed(selector, []string{pattern}) {
			t.Errorf("ModelAllowed(%q, [%q]) = false", selector, pattern)
		}
	}
	if !ModelAllowed("openrouter/glm-5.3", []string{"openrouter/glm-5.?"}) {
		t.Fatal("question mark should match one character")
	}
	if ModelAllowed(selector, nil) || ModelAllowed(selector, []string{"  ", "["}) {
		t.Fatal("empty and malformed patterns should not match")
	}
}

func TestProviderQualifiedAllowlistDoesNotMatchOtherProviders(t *testing.T) {
	allow := []string{"anthropic/claude-fable-5"}
	if !ModelAllowed("anthropic/claude-fable-5", allow) {
		t.Fatal("exact qualified selector did not match")
	}
	selector := "openrouter/anthropic/claude-fable-5"
	for _, pattern := range []string{"anthropic/claude-fable-5", "anthropic/*"} {
		if ModelAllowed(selector, []string{pattern}) {
			t.Errorf("provider-qualified pattern %q allowed %q", pattern, selector)
		}
	}
}
