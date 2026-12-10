package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func ownUsageSummaryOf(entries []SessionEntry) *SessionUsageSummary {
	scan := &UsageScan{}
	for _, entry := range entries {
		scan.foldStoreEntry(entry.Type, entry.ID, entry.Fields)
	}
	return SessionUsageSummaryFrom(scan.totals().Own)
}

func TestDetachedSessionSnapshotRetainsIndependentWindow(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	name := "window-name"
	model := [2]string{"provider", "model"}
	window := SessionWindowView{RetainedIDs: map[string]bool{"kept": true}, DisplayRows: map[string]int{"user": 3}, OlderPathStats: json.RawMessage(`{"total_messages":3}`), Name: &name, Model: &model}
	store.SetWindowView(window)
	t.Cleanup(store.ClearWindowView)
	view := store.publishedSnapshot()
	if view == nil {
		t.Fatal("missing published view")
	}
	detached := view.detachedSessionFile()
	got, ok := detached.windowView()
	if !ok {
		t.Fatal("detached window missing")
	}
	expected := SessionWindowView{RetainedIDs: map[string]bool{"kept": true}, DisplayRows: map[string]int{"user": 3}, OlderPathStats: json.RawMessage(`{"total_messages":3}`), Name: cloneString(&name), Model: &[2]string{"provider", "model"}}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("window: got %#v, want %#v", got, expected)
	}
	window.RetainedIDs["kept"] = false
	window.DisplayRows["user"] = 9
	window.OlderPathStats[0] = 'x'
	name = "changed"
	model[1] = "changed"
	got, _ = detached.windowView()
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("window aliased source: got %#v, want %#v", got, expected)
	}
}

func TestPublishedSessionHeaderIsDetached(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 1)
	store.Header.Git = json.RawMessage(`{"branch":"one"}`)
	store.Header.Rest = types.NewOrderedObject()
	store.Header.Rest.Set("extra", json.RawMessage(`{"name":"one"}`))
	store.publishStoreState()
	view := store.publishedSnapshot()
	want := cloneSessionHeader(store.Header)
	*store.Header.RLMDepth = 99
	store.Header.Git[2] = 'X'
	store.Header.Rest.Values["extra"][2] = 'Y'
	if got := view.detachedSessionFile().Header; !reflect.DeepEqual(got, want) {
		t.Fatalf("published header changed: %+v", got)
	}
	detached := view.detachedSessionFile()
	*detached.Header.RLMDepth = 42
	detached.Header.Git[2] = 'Z'
	if got := view.detachedSessionFile().Header; !reflect.DeepEqual(got, want) {
		t.Fatalf("detached header aliases snapshot: %+v", got)
	}
}

func TestSessionFilePublishedSnapshot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	path := "history"
	data := `{"type":"session","version":3,"id":"history","timestamp":"t","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"old","timestamp":"t","message":{"role":"user","timestamp":1,"content":"old"}}` + "\n" +
		`{"type":"message","id":"kept","parentId":"old","timestamp":"t","message":{"role":"user","timestamp":2,"content":"kept"}}` + "\n" +
		`{"type":"compaction","id":"c","parentId":"kept","timestamp":"t","summary":"summary","firstKeptEntryId":"kept","tokensBefore":1}` + "\n"
	transcripts, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(data), "\n")
	if err := transcripts.Create(context.Background(), path, lines[0]); err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Append(context.Background(), path, lines[1:]...); err != nil {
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
			want := sessionFileSnapshot{Path: s.Path, SessionID: s.SessionID(), LeafID: s.LeafID, header: cloneSessionHeader(s.Header), MessageCount: s.MessageCount(), CompactionCount: s.CompactionCount(), Created: s.Header.Timestamp, AnthropicWarning: s.AnthropicWarningShown(), Goal: rawJSON(GoalStateInSessionStore(s))}
			if leaf := s.ActiveLeafID(); leaf != nil {
				want.ActiveLeafID, want.HasActiveLeaf = *leaf, true
			}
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
			want.OwnUsage = ownUsageSummaryOf(runtimeEntries(s.Entries))
			if ts := s.LastUserPromptTimestamp(); ts != nil {
				want.LastUserPromptMS = *ts
				want.HasLastUserPrompt = true
			}
			actual := *got
			actual.entries, actual.chain, actual.leafIndex, actual.windowLoadedEntries, actual.windowRetainedIDs, actual.windowed = nil, nil, 0, 0, nil, false
			actual.window = nil
			actual.contextTokens, actual.contextHasCompaction, actual.contextPostUsagePositive = 0, false, false
			if !reflect.DeepEqual(actual, want) {
				t.Fatalf("snapshot = %+v, want %+v", actual, want)
			}
		}
		check()
		if _, err := s.PersistEntry("session_info", map[string]json.RawMessage{"name": json.RawMessage(`"renamed"`)}, ""); err != nil {
			t.Fatal(err)
		}
		check()
		s.RecordAnthropicWarningShown()
		check()
		first := s.LeafID
		if _, err := s.PersistEntry("message", map[string]json.RawMessage{"message": json.RawMessage(`{"role":"user","timestamp":3,"content":"new"}`)}, ""); err != nil {
			t.Fatal(err)
		}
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

func TestPublishedContextUsageTracksBranch(t *testing.T) {
	s := NewSessionFile("/work", nil, 0)
	window := uint64(1000)
	check := func() {
		t.Helper()
		got, want := s.publishedSnapshot().contextUsage(&window), StoreContextUsage(s, &window)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("published=%#v full=%#v", got, want)
		}
	}
	check()
	first := s.AppendMessage(json.RawMessage(`{"role":"user","content":"hello"}`), "")
	check()
	assistant := s.AppendMessage(json.RawMessage(`{"role":"assistant","content":"done","usage":{"input":80,"output":2,"totalTokens":82}}`), "")
	check()
	s.AppendEntry("child_usage_attributed", map[string]json.RawMessage{"targetId": json.RawMessage(`"` + assistant + `"`), "aggregateUsage": json.RawMessage(`{"input":90,"output":2,"totalTokens":92}`)}, "")
	check()
	s.AppendEntry("compaction", map[string]json.RawMessage{"summary": json.RawMessage(`"summary"`)}, "")
	check()
	s.AppendMessage(json.RawMessage(`{"role":"user","content":"after"}`), "")
	check()
	s.AppendMessage(json.RawMessage(`{"role":"assistant","content":"reply","usage":{"input":7,"output":1,"totalTokens":8}}`), "")
	check()
	if err := s.BranchTo(&first); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestConnectionStatePublishedContextUsage(t *testing.T) {
	model := types.Model{ID: "fixture", Name: "fixture", Provider: "fixture", Api: "openai-completions", ContextWindow: 1000}
	engine := &AgentSessionEngine{modelSelection: NewModelSelectionState(EngineModelSelection{Provider: &model.Provider, Model: &model.ID}), modelRegistry: core.NewModelRegistry([]types.Model{model}, nil)}
	store := NewSessionFile("/work", nil, 0)
	store.AppendMessage(json.RawMessage(`{"role":"user","content":"hello"}`), "")
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, engine)
	worker.Core.Store = store
	setCreatedForTest(worker)
	response := worker.HandleGetConnectionState()
	if !response.Success {
		t.Fatal(response.Error)
	}
	raw, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		ContextUsage map[string]any `json:"contextUsage"`
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	want := StoreContextUsage(store, &model.ContextWindow)
	want["tokens"] = float64(want["tokens"].(uint64))
	want["contextWindow"] = float64(model.ContextWindow)
	if !reflect.DeepEqual(state.ContextUsage, want) {
		t.Fatalf("got %#v, want %#v", state.ContextUsage, want)
	}
}

func TestPublishedOwnUsageTracksReplacements(t *testing.T) {
	s := NewSessionFile("/work", nil, 0)
	check := func() {
		t.Helper()
		reference := &UsageScan{}
		for _, e := range s.Entries {
			reference.foldStoreEntry(e.Type, e.ID, e.Fields)
		}
		var total Usage
		for _, entry := range reference.entries {
			addSessionUsage(&total, entry.Usage)
		}
		addSessionUsage(&total, reference.billed)
		subtractSessionUsage(&total, reference.attributed)
		want := SessionUsageSummaryFrom(total)
		if got := s.publishedSnapshot().OwnUsage; !reflect.DeepEqual(got, want) {
			t.Fatalf("published=%+v full=%+v", got, want)
		}
	}
	check()
	id := s.AppendMessage(json.RawMessage(`{"role":"assistant","usage":{"input":10,"output":3,"cost":{"total":0.4}}}`), "")
	check()
	s.AppendMessage(json.RawMessage(`{"role":"assistant","usage":{"input":7,"output":2,"cost":{"total":0.2}}}`), "")
	check()
	entry := SessionStoreEntry{Type: "message", ID: id, Fields: map[string]json.RawMessage{"message": json.RawMessage(`{"role":"assistant","usage":{"input":14,"output":4,"cost":{"total":0.6}}}`)}}
	s.appendIndexedEntry(entry)
	s.LeafID = id
	s.publishStoreAppend(entry)
	check()
	s.AppendEntry("child_usage_attributed", map[string]json.RawMessage{"targetId": json.RawMessage(`"` + id + `"`), "childUsage": json.RawMessage(`{"input":3,"output":1}`), "aggregateUsage": json.RawMessage(`{"input":17,"output":5,"cost":{"total":0.6}}`)}, "")
	check()
	if err := s.BranchTo(&id); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestPublishedSnapshotSeesAppendedWarningMarker(t *testing.T) {
	store := NewSessionFile("/work", nil, 0)
	store.AppendEntry("custom", map[string]json.RawMessage{
		"customType": json.RawMessage(`"anthropic_subscription_warning_shown"`),
		"data":       json.RawMessage(`{"shown":true}`),
	}, "")
	if !store.publishedSnapshot().AnthropicWarning {
		t.Fatal("appended warning marker missing from snapshot")
	}
}

func TestPublishedGoalAndLeafFollowActiveBranch(t *testing.T) {
	s := NewSessionFile("/work", nil, 0)
	check := func() {
		t.Helper()
		got := s.publishedSnapshot()
		want := rawJSON(GoalStateInSessionStore(s))
		if !bytes.Equal(got.Goal, want) {
			t.Fatalf("goal: got %s, want %s", got.Goal, want)
		}
		leaf := s.ActiveLeafID()
		if (leaf != nil) != got.HasActiveLeaf || (leaf != nil && *leaf != got.ActiveLeafID) {
			t.Fatalf("leaf: got %+v, want %v", got, leaf)
		}
	}
	check()
	first := s.AppendMessage(json.RawMessage(`{"role":"user","content":"start"}`), "")
	check()
	state := types.GoalState{Status: types.GoalStatusActive, Active: true}
	goal := s.AppendEntry("custom", map[string]json.RawMessage{"customType": rawJSON(GoalStateCustomType), "data": rawJSON(state)}, "")
	check()
	s.AppendEntry("custom", map[string]json.RawMessage{"customType": rawJSON(GoalStateCustomType), "data": json.RawMessage(`{"active":true}`)}, "")
	check()
	if err := s.BranchTo(&first); err != nil {
		t.Fatal(err)
	}
	check()
	if err := s.BranchTo(&goal); err != nil {
		t.Fatal(err)
	}
	check()
	if err := s.BranchTo(nil); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestPublishedTranscriptViewSurvivesAttributionAndAppend(t *testing.T) {
	s := NewSessionFile("/work", nil, 0)
	target := s.AppendMessage(json.RawMessage(`{"role":"assistant","usage":{"input":5,"totalTokens":5}}`), "")
	held := s.publishedSnapshot()
	original := append(json.RawMessage(nil), held.entries[0].Fields["message"]...)
	appended, replace := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := s.AppendChildUsageOnce("report", target, Usage{Input: 3, TotalTokens: 3}, nil)
		if err == nil {
			s.AppendMessage(json.RawMessage(`{"role":"user","content":"new"}`), "")
		}
		close(appended)
		<-replace
		if err == nil {
			err = s.ReplaceWithBranch(&target)
		}
		done <- err
	}()
	for range 100 {
		_ = bytes.Equal(held.entries[0].Fields["message"], original)
	}
	<-appended
	beforeReplace := s.publishedSnapshot()
	close(replace)
	for range 100 {
		_ = len(beforeReplace.entries)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(held.entries) != 1 || !bytes.Equal(held.entries[0].Fields["message"], original) {
		t.Fatalf("held transcript changed: %s", held.entries[0].Fields["message"])
	}
	if len(beforeReplace.entries) != 3 || len(s.publishedSnapshot().entries) != 1 {
		t.Fatal("branch replacement changed a held view")
	}
}

func TestPublishedTranscriptViewWaitsForPersistence(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	s := NewSessionFile("/work", nil, 0)
	s.Path = filepath.Join(t.TempDir(), "session.jsonl")
	if err := s.Rewrite(); err != nil {
		t.Fatal(err)
	}
	s.AppendMessage(json.RawMessage(`{"role":"user","content":"pending"}`), "")
	if got := len(s.publishedSnapshot().entries); got != 0 {
		t.Fatalf("published %d entries before persistence", got)
	}
	if err := s.PersistAppended(0); err != nil {
		t.Fatal(err)
	}
	if got := len(s.publishedSnapshot().entries); got != 1 {
		t.Fatalf("published %d entries after persistence", got)
	}

}

func TestPublishedTranscriptViewWaitsForBranchRewrite(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	s := NewSessionFile("/work", nil, 0)
	s.Path = filepath.Join(t.TempDir(), "session.jsonl")
	if err := s.Rewrite(); err != nil {
		t.Fatal(err)
	}
	first, err := s.PersistEntry("message", map[string]json.RawMessage{"message": json.RawMessage(`{"role":"user","content":"first"}`)}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PersistEntry("message", map[string]json.RawMessage{"message": json.RawMessage(`{"role":"user","content":"second"}`)}, ""); err != nil {
		t.Fatal(err)
	}
	held := s.publishedSnapshot()
	if err := s.ReplaceWithBranch(&first); err != nil {
		t.Fatal(err)
	}
	if got := len(s.publishedSnapshot().entries); got != 2 {
		t.Fatalf("published branch with %d entries before rewrite", got)
	}
	if err := s.PersistAppended(0); err == nil {
		t.Fatal("appended to a staged branch replacement")
	}
	done := make(chan error, 1)
	go func() { done <- s.Rewrite() }()
	for range 100 {
		_ = len(held.entries)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(held.entries) != 2 || len(s.publishedSnapshot().entries) != 1 {
		t.Fatal("rewrite changed held view or failed to publish replacement")
	}
}
