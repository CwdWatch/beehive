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
			want := sessionFileSnapshot{Path: s.Path, SessionID: s.SessionID(), LeafID: s.LeafID, MessageCount: s.MessageCount(), CompactionCount: s.CompactionCount(), Created: s.Header.Timestamp, AnthropicWarning: s.AnthropicWarningShown()}
			if p := s.Header.ParentSession; p != nil {
				want.ParentPath, want.HasParentPath = *p, true
			}
			if p := s.SessionName(); p != nil {
				want.Name, want.HasName = *p, true
			}
			if p := s.FirstMessage(); p != nil {
				want.FirstMessage, want.HasFirstMessage = *p, true
			}
			if p := s.ScanMessageScalars().LastTimestampMS; p != nil {
				want.LastActivityMS, want.HasLastActivity = *p, true
			}
			if ts := s.LastUserPromptTimestamp(); ts != nil {
				want.LastUserPromptMS = *ts
				want.HasLastUserPrompt = true
			}
			if !reflect.DeepEqual(*got, want) {
				t.Fatalf("snapshot = %+v, want %+v", *got, want)
			}
		}
		check()
		s.AppendEntry("session_info", map[string]json.RawMessage{"name": json.RawMessage(`"renamed"`)}, "")
		check()
		s.RecordAnthropicWarningShown()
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

func TestSessionFilePublishedSummaryFromEmpty(t *testing.T) {
	parent := "/work/parent"
	s := NewSessionFile("/work", &parent, 0)
	first := s.AppendMessage(json.RawMessage(`{"role":"user","timestamp":123,"content":"hello"}`), "")
	s.AppendEntry("session_info", map[string]json.RawMessage{"name": json.RawMessage(`"named"`)}, "")
	got := s.publishedSnapshot()
	if got.FirstMessage != "hello" || !got.HasFirstMessage || got.Name != "named" || !got.HasName || got.LastActivityMS != 123 || !got.HasLastActivity || got.ParentPath != parent || !got.HasParentPath {
		t.Fatalf("snapshot: %+v", got)
	}
	if err := s.BranchTo(&first); err != nil {
		t.Fatal(err)
	}
	if got := s.publishedSnapshot(); got.Name != "named" || got.FirstMessage != "hello" {
		t.Fatalf("branch snapshot: %+v", got)
	}
}
