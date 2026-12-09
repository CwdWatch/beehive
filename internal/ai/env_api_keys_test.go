package ai

import (
	"reflect"
	"testing"
)

func TestSupportedProviderEnvironmentKeys(t *testing.T) {
	for provider, want := range map[string][]string{
		"anthropic": {"ANTHROPIC_OAUTH_TOKEN", "ANTHROPIC_API_KEY"},
		"openai":    {"OPENAI_API_KEY"}, "deepseek": {"DEEPSEEK_API_KEY"},
		"openrouter": {"OPENROUTER_API_KEY"}, "orcarouter": {"ORCAROUTER_API_KEY"},
		"github-copilot": nil, "xai": nil, "google-vertex": nil, "amazon-bedrock": nil,
	} {
		if got := GetAPIKeyEnvVars(provider); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v, want %v", provider, got, want)
		}
	}
	t.Setenv("AWS_PROFILE", "test")
	if got := GetEnvAPIKey("amazon-bedrock"); got != "" {
		t.Errorf("removed provider authenticated: %q", got)
	}
}
