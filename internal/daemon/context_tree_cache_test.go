package daemon

import (
	"testing"
	"time"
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

func TestContextTreeCacheColdLiveFallbackAndExcludedSnapshot(t *testing.T) {
	c := NewContextTreeCache()
	sid := "session"
	got := c.ServeChildren(&sid, []map[string]any{{"id": "live", "label": "live", "status": "working"}})
	if len(got) != 1 || got[0]["id"] != "live" || got[0]["totalUsage"].(map[string]any)["input"] != uint64(0) {
		t.Fatalf("cold live fallback: %#v", got)
	}
	c.state = &CachedContextTreeWalk{SessionID: sid, LiveNodes: map[string]map[string]any{}, ExcludedSnapshots: map[string]struct{}{contextTreeSnapshotKey(map[string]any{"id": "gone", "activeSessionId": "runtime", "sessionDir": "dir"}): {}}}
	stale := map[string]any{"id": "gone", "activeSessionId": "runtime", "sessionDir": "dir", "label": "stale", "status": "done"}
	if got = c.ServeChildren(&sid, []map[string]any{stale}); len(got) != 0 {
		t.Fatalf("excluded stale roster row reappeared: %#v", got)
	}
	stale["status"] = "cancelled"
	if got = c.ServeChildren(&sid, []map[string]any{stale}); len(got) != 0 {
		t.Fatalf("status change must not alter snapshot identity: %#v", got)
	}
}

func TestContextTreeSnapshotKeyUsesIdentityOnly(t *testing.T) {
	a := map[string]any{"id": "child", "activeSessionId": "runtime", "sessionDir": "dir", "status": "working", "durationMs": 1}
	b := map[string]any{"id": "child", "activeSessionId": "runtime", "sessionDir": "dir", "status": "completed", "durationMs": 99}
	if contextTreeSnapshotKey(a) != contextTreeSnapshotKey(b) {
		t.Fatal("mutable roster fields changed snapshot identity")
	}
	b["activeSessionId"] = "replacement"
	if contextTreeSnapshotKey(a) == contextTreeSnapshotKey(b) {
		t.Fatal("replacement runtime must have distinct identity")
	}
}

func TestContextTreeCacheNewLiveChildUsesPersistedBody(t *testing.T) {
	c := NewContextTreeCache()
	sid := "session"
	c.state = &CachedContextTreeWalk{SessionID: sid, LiveNodes: map[string]map[string]any{}, Persisted: []map[string]any{{"id": "late", "status": "idle", "totalUsage": map[string]any{"input": uint64(77)}}}, ExcludedSnapshots: map[string]struct{}{}}
	got := c.ServeChildren(&sid, []map[string]any{{"id": "late", "label": "fresh", "status": "working"}})
	if len(got) != 1 || got[0]["status"] != "working" || got[0]["totalUsage"].(map[string]any)["input"] != uint64(77) {
		t.Fatalf("live identity should overlay persisted body: %#v", got)
	}
}
