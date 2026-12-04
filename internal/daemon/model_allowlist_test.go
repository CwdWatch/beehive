package daemon

import "testing"

func TestAllowlistFailsClosedAndMatchesModelPatterns(t *testing.T) {
	if (DaemonAllowlist{Kind: AllowlistUnreadable}).Allows("openai/gpt") {
		t.Fatal("unreadable policy allowed a model")
	}
	allowed := DaemonAllowlist{Kind: AllowlistPatterns, Values: []string{"OpenAI/gpt-*"}}
	if !allowed.AllowsModel("openai", "gpt-4") {
		t.Fatal("case-insensitive glob did not match")
	}
	if allowed.AllowsModel("anthropic", "gpt-4") {
		t.Fatal("provider-specific glob matched another provider")
	}
}
