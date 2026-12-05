package daemon

import "testing"

func TestResolvePluginTurnRouteFiltersAndClampsTarget(t *testing.T) {
	router := RoutedModel{Provider: PluginProvider, ID: "big", ContextWindow: 50_000, MaxTokens: 1_000}
	catalog := []RoutedModel{
		{Provider: "battery", ID: "mock-1", ContextWindow: 128_000, MaxTokens: 4_096},
		{Provider: PluginProvider, ID: "other"},
		{Provider: "denied", ID: "hidden"},
	}
	policy := DaemonAllowlist{Kind: AllowlistSelected, Values: []string{"battery/mock-1"}}
	got, err := ResolvePluginTurnRoute(router, catalog, policy, PluginRouteFacts{HasImages: true}, func(_ RoutedModel, available []RoutedModel, facts PluginRouteFacts) (RoutedModel, error) {
		if len(available) != 1 || available[0].Provider != "battery" || !facts.HasImages {
			t.Fatalf("unexpected route inputs: available=%#v facts=%#v", available, facts)
		}
		return available[0], nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Provider != "battery" || got.ID != "mock-1" || got.ContextWindow != 50_000 || got.MaxTokens != 1_000 {
		t.Fatalf("unexpected routed model: %#v", got)
	}
}
