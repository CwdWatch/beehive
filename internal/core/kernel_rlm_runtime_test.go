package core

import "testing"

func TestRlmModelMatchesRankAndNormalize(t *testing.T) {
	models := []RlmModelInfo{{"z", "abc", "Alpha"}, {"a", "other", "Alpha other"}, {"p", "alpha-id", ""}}
	got := FindRlmModelMatches("alpha", models, 3)
	if len(got) != 3 || got[0].Selector != "z/abc" || got[1].Selector != "p/alpha-id" {
		t.Fatalf("unexpected ranked matches: %#v", got)
	}
	if got := CreateDefaultRlmSubagentSessionName("Café review", "sub-12345678"); got != "subagent-cafe-review-12345678" {
		t.Fatalf("name=%q", got)
	}
}
