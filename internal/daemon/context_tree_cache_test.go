package daemon

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestContextTreeReadsFullHistoryWithoutChangingResidentWindow(t *testing.T) {
	data := `{"type":"session","id":"s","timestamp":"t","cwd":"/"}
{"type":"message","id":"old","timestamp":"t","message":{"role":"assistant","content":[],"usage":{"input":20,"output":2,"totalTokens":22}}}
{"type":"message","id":"tail","parentId":"old","timestamp":"t","message":{"role":"assistant","content":[],"usage":{"input":5,"output":1,"totalTokens":6}}}
`
	path := seedDBTranscript(t, data)
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	store.Entries = store.Entries[1:]
	store.byID = map[string]int{"tail": 0}
	store.SetWindowView(SessionWindowView{LoadedEntries: 1})
	if _, err := store.PersistEntry("message", map[string]json.RawMessage{"message": json.RawMessage(`{"role":"assistant","content":[],"usage":{"input":7,"output":1,"totalTokens":8}}`)}, "t"); err != nil {
		t.Fatal(err)
	}
	leaf := store.LeafID
	worker := NewWorker(WorkerConfig{ActiveSessionID: "s"}, nil)
	worker.Core.Store = store
	setCreatedForTest(worker)
	response := worker.HandleGetContextTree()
	if !response.Success {
		t.Fatalf("context tree failed: %#v", response)
	}
	tree := response.Data.(map[string]any)
	if usage := tree["ownUsage"].(Usage); usage.Input != 32 || usage.Output != 4 {
		t.Fatalf("full history and resident tail usage: %#v", usage)
	}
	if _, ok := store.windowView(); !ok || len(store.Entries) != 2 || store.LeafID != leaf {
		t.Fatalf("resident window changed: %#v", store)
	}
}

func TestContextTreeRefreshLoadsLiveChildOutsideArtifacts(t *testing.T) {
	data := `{"type":"session","id":"child","timestamp":"t","cwd":"/"}
{"type":"message","id":"a","timestamp":"t","message":{"role":"assistant","content":[],"usage":{"input":42,"totalTokens":42}}}
`
	childID := seedDBTranscript(t, data)
	dir := os.Getenv("BEEHIVE_CODING_AGENT_DIR")
	children := NewSupervisorChildSessions(nil, dir, "parent", "")
	children.Register(ChildRecord{ChildID: "sub-live", SessionID: &childID, Label: "live", State: RunningRunState()})
	engine, err := NewAgentSessionEngine(AgentEngineConfig{AgentDir: dir, CWD: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	engine.children = children
	worker := NewWorker(WorkerConfig{AgentDir: dir}, engine)
	worker.Core.Store = &SessionFile{Header: SessionHeader{ID: "parent"}}
	worker.Core.Store.publishStoreState()
	setCreatedForTest(worker)
	if response := worker.HandleAttach(json.RawMessage(`{}`)); !response.Success {
		t.Fatalf("attach failed: %#v", response)
	}
	// An attach walk without the live roster would consume the cache's
	// refresh interval and prevent /context from loading this child.
	worker.contextTree.refreshMu.Lock()
	worker.contextTree.refreshMu.Unlock()
	if response := worker.HandleGetContextTree(); !response.Success {
		t.Fatalf("context tree failed: %#v", response)
	}
	worker.contextTree.refreshMu.Lock()
	worker.contextTree.refreshMu.Unlock()
	id := "parent"
	rows := worker.contextTree.ServeChildren(&id, []map[string]any{{"id": "sub-live", "label": "live", "status": "working"}})
	if len(rows) != 1 || rows[0]["totalUsage"] != (Usage{Input: 42, TotalTokens: 42}) {
		t.Fatalf("live child usage missing: %#v", rows)
	}
}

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

func TestContextTreeCachePokeQueuesDifferentSession(t *testing.T) {
	c := NewContextTreeCache()
	first, second := "first", "second"
	started := make(chan struct{})
	release := make(chan struct{})
	secondWalk := make(chan struct{})
	walk := func(_ context.Context, id, file string) (*CachedContextTreeWalk, error) {
		if id == first {
			close(started)
			<-release
		} else if id == second {
			close(secondWalk)
		}
		return &CachedContextTreeWalk{SessionID: id, LiveNodes: map[string]map[string]any{}, ExcludedSnapshots: map[string]struct{}{}}, nil
	}
	c.PokeRefresh(context.Background(), &first, "", walk)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first walk did not start")
	}
	c.PokeRefresh(context.Background(), &second, "", walk)
	close(release)
	select {
	case <-secondWalk:
	case <-time.After(time.Second):
		t.Fatal("pending session was not walked")
	}
	deadline := time.After(time.Second)
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		c.stateMu.Lock()
		stored := c.state != nil && c.state.SessionID == second
		c.stateMu.Unlock()
		if stored {
			break
		}
		select {
		case <-deadline:
			t.Fatal("pending session result was not stored")
		case <-ticker.C:
		}
	}
}

func TestContextTreeCacheInFlightWalkHonorsInvalidation(t *testing.T) {
	c := NewContextTreeCache()
	sid := "session"
	started := make(chan struct{})
	release := make(chan struct{})
	walk := func(_ context.Context, id, file string) (*CachedContextTreeWalk, error) {
		close(started)
		<-release
		return &CachedContextTreeWalk{SessionID: id, LiveNodes: map[string]map[string]any{"gone": {"id": "gone"}}, Persisted: []map[string]any{{"id": "gone"}}, ExcludedSnapshots: map[string]struct{}{}}, nil
	}
	c.PokeRefresh(context.Background(), &sid, "", walk)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("walk did not start")
	}
	c.InvalidateChild("gone")
	close(release)
	deadline := time.After(time.Second)
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		c.stateMu.Lock()
		stored := c.state != nil
		c.stateMu.Unlock()
		if stored {
			break
		}
		select {
		case <-deadline:
			t.Fatal("walk result was not stored")
		case <-ticker.C:
		}
	}
	if got := c.ServeChildren(&sid, nil); len(got) != 0 {
		t.Fatalf("in-flight stale walk restored invalidated child: %#v", got)
	}
}

func TestContextTreeWalkMergesRosterLedgerAndUsageSources(t *testing.T) {
	roster := []map[string]any{{"id": "live", "label": "fresh", "status": "working", "sessionDir": "live-dir"}, {"id": "deleted", "label": "stale", "status": "done", "sessionDir": "gone-dir"}}
	gotSkip := map[string]struct{}{}
	sources := contextTreeWalkSources{
		loadLive: func(row map[string]any) (string, map[string]any) {
			if row["id"] == "deleted" {
				return "gone-file", map[string]any{"id": "deleted", "totalUsage": map[string]any{"input": uint64(9)}}
			}
			return "live-file", map[string]any{"id": "live", "label": "old", "status": "idle", "totalUsage": map[string]any{"input": uint64(42)}}
		},
		isTombstonedFile: func(path string) bool { return path == "gone-file" },
		tombstonedIDs: func(parent string) map[string]struct{} {
			if parent != "parent-file" {
				t.Fatalf("ledger queried for %q", parent)
			}
			return map[string]struct{}{"deleted": {}}
		},
		loadPersisted: func(id string, skip map[string]struct{}) []any {
			if id != "parent" {
				t.Fatalf("wrong tree session %q", id)
			}
			gotSkip = skip
			return []any{map[string]any{"id": "disk"}}
		},
		deletedNodes: func(file string) []any {
			if file != "parent-file" {
				t.Fatalf("wrong deleted parent %q", file)
			}
			return []any{map[string]any{"id": "deleted:gone-file", "deleted": true}}
		},
	}
	walk := assembleContextTreeWalk("parent", roster, "parent-file", sources)
	if len(walk.LiveNodes) != 1 || walk.LiveNodes["live"]["label"] != "fresh" || walk.LiveNodes["live"]["totalUsage"].(map[string]any)["input"] != uint64(42) {
		t.Fatalf("live usage/identity merge: %#v", walk.LiveNodes)
	}
	if _, ok := walk.ExcludedSnapshots[contextTreeSnapshotKey(roster[1])]; !ok {
		t.Fatal("tombstoned stale roster snapshot not excluded")
	}
	if _, ok := gotSkip["live"]; !ok {
		t.Fatalf("live ids not excluded from persisted walk: %#v", gotSkip)
	}
	if _, ok := gotSkip["deleted"]; !ok {
		t.Fatalf("ledger tombstone missing from skip set: %#v", gotSkip)
	}
	if len(walk.Persisted) != 2 || walk.Persisted[1]["deleted"] != true {
		t.Fatalf("persisted and deleted ledger rows: %#v", walk.Persisted)
	}
}

func TestContextTreeCacheServingReturnsIndependentNestedValues(t *testing.T) {
	c := NewContextTreeCache()
	sid := "session"
	c.state = &CachedContextTreeWalk{SessionID: sid, LiveNodes: map[string]map[string]any{}, Persisted: []map[string]any{{"id": "child", "totalUsage": map[string]any{"input": uint64(10)}, "children": []any{map[string]any{"id": "grandchild"}}}}, ExcludedSnapshots: map[string]struct{}{}}
	first := c.ServeChildren(&sid, nil)
	first[0]["totalUsage"].(map[string]any)["input"] = uint64(0)
	first[0]["children"].([]any)[0].(map[string]any)["id"] = "mutated"
	next := c.ServeChildren(&sid, nil)
	if next[0]["totalUsage"].(map[string]any)["input"] != uint64(10) || next[0]["children"].([]any)[0].(map[string]any)["id"] != "grandchild" {
		t.Fatalf("caller mutation changed cache: %#v", next)
	}
}
