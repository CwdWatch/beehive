package daemon

import (
	"encoding/json"
	"reflect"
	"testing"
)

type recordingListBackend struct {
	listTestBackend
	active string
	limit  uint64
	cursor *string
}

func (b *recordingListBackend) ListSavedSessions(active string, limit uint64, cursor *string) (map[string]any, error) {
	b.active, b.limit, b.cursor = active, limit, cursor
	return b.page, nil
}

func TestAcpListPaginationFixture(t *testing.T) {
	var page map[string]any
	const fixture = `{"sessions":[{"id":"one","cwd":"/work","name":"","firstMessage":"fallback","modified":"2026-01-01T00:00:00Z","messageCount":1},{"id":"two","cwd":"/elsewhere","messageCount":1}],"nextCursor":"page-3"}`
	if err := json.Unmarshal([]byte(fixture), &page); err != nil {
		t.Fatal(err)
	}
	backend := &recordingListBackend{listTestBackend: listTestBackend{page: page}}
	state := &AcpDaemonState{}
	state.Binding.ActiveSessionID = "active"
	sink := make(AcpFrameSink, 1)
	AcpHandleSessionList("request", map[string]any{"cwd": "/work", "cursor": "page-2"}, state, backend, sink)
	if backend.active != "active" || backend.limit != 100 || backend.cursor == nil || *backend.cursor != "page-2" {
		t.Fatalf("backend request: active=%q limit=%d cursor=%v", backend.active, backend.limit, backend.cursor)
	}
	title, updated := "", "2026-01-01T00:00:00Z"
	next := any("page-3")
	want := map[string]any{"jsonrpc": "2.0", "id": "request", "result": acpListResult{Sessions: []acpListSession{{SessionID: "one", Cwd: "/work", Title: &title, UpdatedAt: &updated}}, NextCursor: &next}}
	if got := <-sink; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}
