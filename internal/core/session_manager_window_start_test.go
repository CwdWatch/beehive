package core

import (
	"context"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestOpenWindowedSessionManager(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	store, err := DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id := "window-start"
	if err = store.Create(ctx, id, `{"type":"session","id":"window-start","version":3,"cwd":"/tmp","timestamp":"2026-01-01T00:00:00Z"}`); err != nil {
		t.Fatal(err)
	}
	if err = store.Append(ctx, id, `{"type":"message","id":"old","parentId":null,"message":{"role":"user","content":"old","timestamp":1}}`, `{"type":"message","id":"kept","parentId":"old","message":{"role":"user","content":"kept","timestamp":2}}`, `{"type":"compaction","id":"compact","parentId":"kept","firstKeptEntryId":"kept","summary":"summary","tokensBefore":1}`); err != nil {
		t.Fatal(err)
	}
	m, err := OpenWindowedSessionManager("/tmp", id)
	if err != nil {
		t.Fatal(err)
	}
	if m.IsFullHistory() || m.SessionID() != id || m.SessionFile() != id {
		t.Fatalf("manager not windowed: id=%s file=%s full=%v", m.SessionID(), m.SessionFile(), m.IsFullHistory())
	}
	if len(m.RetainedEntries()) >= 4 {
		t.Fatalf("loaded old transcript: %d", len(m.RetainedEntries()))
	}
	full := NewSessionManager("/tmp")
	full.SetSessionFile(id, nil)
	if got, want := m.ActiveContext(), full.ActiveContext(); !reflect.DeepEqual(got, want) {
		t.Fatalf("window context differs from full history: got %#v want %#v", got, want)
	}
	if _, err := m.AppendCustomMessageRetained("test", types.UserContent{Text: "test"}, false, nil); err != nil {
		t.Fatal(err)
	}
}
