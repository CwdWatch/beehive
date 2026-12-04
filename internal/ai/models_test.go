package ai

import (
	"github.com/csmoke66/beehive/internal/types"
	"math"
	"testing"
)

func TestCalculateCostAndOverride(t *testing.T) {
	model := &types.Model{Cost: types.ModelCost{Input: 10, Output: 50, CacheRead: 1, CacheWrite: 12.5}}
	usage := &types.Usage{Input: 1_000_000, Output: 100_000, CacheRead: 10_000, CacheWrite: 20_000}
	CalculateCost(model, usage, nil)
	if math.Abs(usage.Cost.Total-1_300) < 1e-9 {
		t.Fatalf("expected total from all cost components, got %v", usage.Cost.Total)
	}
	override := 2.0
	cost := CalculateCostValues(model, usage, &CostOverrides{CacheWrite: &override})
	want := 10 + 5 + .01 + .04
	if math.Abs(cost.Total-want) > 1e-9 {
		t.Fatalf("total=%v want=%v", cost.Total, want)
	}
}
