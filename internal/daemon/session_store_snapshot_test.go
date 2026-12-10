package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSessionFilePublishedSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	data := `{"type":"session","version":3,"id":"history","timestamp":"t","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"old","timestamp":"t","message":{"role":"user","timestamp":1,"content":"old"}}` + "\n" +
		`{"type":"message","id":"kept","parentId":"old","timestamp":"t","message":{"role":"user","timestamp":2,"content":"kept"}}` + "\n" +
		`{"type":"compaction","id":"c","parentId":"kept","timestamp":"t","summary":"summary","firstKeptEntryId":"kept","tokensBefore":1}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	for _, open := range []func(string) (*SessionFile, error){OpenSessionFile, OpenSessionFileWindowed} {
		s, err := open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer s.ClearWindowView()
		check := func() {
			t.Helper()
			got := s.publishedSnapshot()
			want := sessionFileSnapshot{Path: s.Path, SessionID: s.SessionID(), LeafID: s.LeafID, MessageCount: s.MessageCount(), CompactionCount: s.CompactionCount()}
			if ts := s.LastUserPromptTimestamp(); ts != nil {
				want.LastUserPromptMS = *ts
				want.HasLastUserPrompt = true
			}
			if !reflect.DeepEqual(*got, want) {
				t.Fatalf("snapshot = %+v, want %+v", *got, want)
			}
		}
		check()
		first := s.LeafID
		s.AppendMessage(json.RawMessage(`{"role":"user","timestamp":3,"content":"new"}`), "")
		check()
		if err := s.BranchTo(&first); err != nil {
			t.Fatal(err)
		}
		check()
	}
}

func TestSessionFilePublishedSnapshotConcurrent(t *testing.T) {
	s := NewSessionFile("/work", nil, 0)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			s.AppendMessage(json.RawMessage(`{"role":"user","timestamp":3}`), "")
		}
	}()
	for {
		select {
		case <-done:
			if got := s.publishedSnapshot(); got.MessageCount != 100 {
				t.Fatalf("count = %d", got.MessageCount)
			}
			return
		default:
			_ = s.publishedSnapshot().MessageCount
		}
	}
}
