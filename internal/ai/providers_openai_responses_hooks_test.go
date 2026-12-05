package ai

import "testing"

func TestApplyServiceTierPricing(t *testing.T) {
	cost := map[string]float64{"input": 2, "output": 3, "cache_read": 4, "cache_write": 1, "total": 10}
	tier := "priority"
	ApplyServiceTierPricing(cost, "gpt-5.5", &tier)
	want := map[string]float64{"input": 5, "output": 7.5, "cache_read": 10, "cache_write": 2.5, "total": 25}
	for key, value := range want {
		if cost[key] != value {
			t.Fatalf("cost[%q] = %v, want %v", key, cost[key], value)
		}
	}
}
