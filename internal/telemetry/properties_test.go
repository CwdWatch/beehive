package telemetry

import "testing"

func TestPropertiesMergeRejectsStructuredValues(t *testing.T) {
	base := NewProperties()
	base.Set("keep", "yes")
	base.Merge(Properties{"keep": "over", "bad": []any{1}})
	if got, ok := base.Get("keep"); !ok || got != "over" {
		t.Fatalf("Merge should replace primitive values, got %v", got)
	}
	if _, ok := base.Get("bad"); ok {
		t.Fatal("Merge accepted a structured value")
	}
}
