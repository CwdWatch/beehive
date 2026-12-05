package daemon

import "testing"

func TestCreateDaemonEventMetaUsesCanonicalCursorAndTimestamp(t *testing.T) {
	at, generation := "2026-12-05T00:00:00Z", "g2"
	meta := CreateDaemonEventMeta("session-a", 17, &at, &generation)
	if meta.ID != "session-a:17" || meta.Protocol != CurrentProtocolInfo() || meta.ActiveSessionID == nil || *meta.ActiveSessionID != "session-a" || meta.Sequence == nil || *meta.Sequence != 17 || meta.Cursor == nil || meta.Cursor.Generation != generation || meta.Cursor.Sequence != 17 || meta.EmittedAt != at || meta.Replayed != nil {
		t.Fatalf("meta=%#v", meta)
	}
	fallback := CreateDaemonEventMeta("session-b", 3, nil, nil)
	if fallback.Cursor == nil || fallback.Cursor.Generation != "session-b" || fallback.EmittedAt == "" {
		t.Fatalf("fallback meta=%#v", fallback)
	}
}
