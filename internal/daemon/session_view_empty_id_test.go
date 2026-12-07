package daemon

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestViewEmptyIDTraversal(t *testing.T) {
	empty, child := "", "child"
	fields := map[string]json.RawMessage{"message": viewTestMessage("user", "x")}
	entries := []SessionStoreEntry{
		newViewTestEntry(empty, "message", nil, fields),
		newViewTestEntry(child, "message", &empty, fields),
	}
	for _, indexed := range []bool{false, true} {
		t.Run(map[bool]string{false: "unindexed", true: "indexed"}[indexed], func(t *testing.T) {
			s := &SessionFile{Entries: entries, LeafID: child, byID: map[string]int{"": 0, child: 1}}
			if indexed {
				s.byID, s.chain = indexSessionEntries(entries)
			}
			ids := func(es []SessionStoreEntry) []string {
				out := make([]string, 0, len(es))
				for _, e := range es {
					out = append(out, e.ID)
				}
				return out
			}
			if got := ids(s.BranchBridged()); !reflect.DeepEqual(got, []string{"", child}) {
				t.Errorf("bridged: %q", got)
			}
			if got := ids(s.BranchView()); !reflect.DeepEqual(got, []string{"", child}) {
				t.Errorf("view: %q", got)
			}
			for _, from := range []string{"start", "end"} {
				page := s.TranscriptPage(TranscriptPage{From: from, Limit: 10})
				if page == nil || len(page.Messages) != 2 || page.FirstEntryID == nil || *page.FirstEntryID != "" || page.LastEntryID == nil || *page.LastEntryID != child {
					t.Errorf("%s page: %+v", from, page)
				}
			}
			pageAfter := s.TranscriptPage(TranscriptPage{From: "start", After: &empty, Limit: 10})
			if pageAfter == nil || len(pageAfter.Messages) != 1 || pageAfter.FirstEntryID == nil || *pageAfter.FirstEntryID != child {
				t.Errorf("after empty anchor: %+v", pageAfter)
			}
			pageBefore := s.TranscriptPage(TranscriptPage{Before: &child, Limit: 10})
			if pageBefore == nil || len(pageBefore.Messages) != 1 || pageBefore.FirstEntryID == nil || *pageBefore.FirstEntryID != empty {
				t.Errorf("before child: %+v", pageBefore)
			}
			s.LeafID = empty
			if got := ids(s.BranchBridged()); !reflect.DeepEqual(got, []string{""}) {
				t.Errorf("empty leaf bridged: %q", got)
			}
			page := s.TranscriptPage(TranscriptPage{From: "start", Limit: 10})
			if page == nil || len(page.Messages) != 1 || page.FirstEntryID == nil || *page.FirstEntryID != "" {
				t.Errorf("empty leaf page: %+v", page)
			}
			s.leafCleared = true
			if len(s.BranchBridged()) != 0 || len(s.BranchView()) != 0 {
				t.Error("cleared leaf traversed")
			}
		})
	}
}

func TestViewEmptyIDCycle(t *testing.T) {
	empty, child := "", "child"
	entries := []SessionStoreEntry{newViewTestEntry(empty, "message", &child, nil), newViewTestEntry(child, "message", &empty, nil)}
	s := &SessionFile{Entries: entries, LeafID: child, byID: map[string]int{"": 0, child: 1}}
	if got := s.BranchBridged(); len(got) != 2 {
		t.Errorf("bridged cycle length: %d", len(got))
	}
	if got := s.BranchView(); len(got) != 2 {
		t.Errorf("view cycle length: %d", len(got))
	}
}
