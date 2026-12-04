package daemon

import (
	"testing"
)

func TestContextTreeCacheServeAndInvalidate(t *testing.T) {
	c := NewContextTreeCache()
	now := time.Now()
	sid := "s"
	c.state = &CachedContextTreeWalk{ComputedAt: now, SessionID: sid, LiveNodes: map[string]map[string]any{"a": {"id": "a", "totalUsage": map[string]any{"input": uint64(17)}}}, Persisted: []map[string]any{{"id": "b"}}, ExcludedSnapshots: map[string]struct{}{}}
	got := c.ServeChildren(&sid, []map[string]any{{"id": "a", "label": "fresh", "status": "working"}})
	if len(got) != 2 || got[0]["label"] != "fresh" || got[0]["totalUsage"].(map[string]any)["input"] != uint64(17) {
		t.Fatalf("cached live overlay: %#v", got)
	}
	c.InvalidateChild("a")
	got = c.ServeChildren(&sid, nil)
	if len(got) != 1 || got[0]["id"] != "b" {
		t.Fatalf("invalidation: %#v", got)
	}
	other := "other"
	if got = c.ServeChildren(&other, nil); len(got) != 0 {
		t.Fatalf("session leak: %#v", got)
	}
}
