package daemon

import (
	"encoding/json"
	"testing"
)

func newViewTestEntry(id, kind string, parent *string, fields map[string]json.RawMessage) SessionStoreEntry {
	return SessionStoreEntry{ID: id, Type: kind, ParentID: parent, Fields: fields}
}
func viewTestMessage(role string, content any) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"role": role, "content": content, "timestamp": uint64(1)})
	return b
}
func TestTranscriptTailDoesNotProjectTheOlderBranch(t *testing.T) {
	allocations := func(count int, anchored bool) float64 {
		store := NewSessionFile(t.TempDir(), nil, 0)
		for range count {
			store.AppendEntry("custom_message", map[string]json.RawMessage{"content": json.RawMessage(`"older"`)}, "")
		}
		last := store.AppendMessage(viewTestMessage("user", "tail"), "")
		request := TranscriptPage{From: "end", Limit: 1}
		if anchored {
			anchor := store.AppendMessage(viewTestMessage("user", "exclusive"), "")
			request.Before = &anchor
		}
		return testing.AllocsPerRun(3, func() {
			page := store.TranscriptPage(request)
			if len(page.Messages) != 1 || page.LastEntryID == nil || *page.LastEntryID != last || !page.More {
				t.Fatalf("unexpected tail: %+v", page)
			}
		})
	}
	for _, tc := range []struct {
		name     string
		anchored bool
	}{{name: "tail"}, {name: "before", anchored: true}} {
		t.Run(tc.name, func(t *testing.T) {
			short, long := allocations(10, tc.anchored), allocations(1000, tc.anchored)
			if long > short+24 {
				t.Fatalf("page allocations scale with old history: short=%v, long=%v", short, long)
			}
		})
	}
}

func TestForwardTranscriptPageDoesNotProjectLaterHistory(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	after := store.AppendMessage(viewTestMessage("user", "exclusive"), "")
	first := store.AppendMessage(viewTestMessage("user", "page"), "")
	store.AppendMessage(viewTestMessage("user", "next page"), "")
	appendLater := func(count int) {
		for range count {
			store.AppendEntry("custom_message", map[string]json.RawMessage{"content": json.RawMessage(`"later"`)}, "")
		}
	}
	appendLater(10)
	allocations := func() float64 {
		return testing.AllocsPerRun(3, func() {
			page := store.TranscriptPage(TranscriptPage{From: "start", After: &after, Limit: 1})
			if page == nil || len(page.Messages) != 1 || page.FirstEntryID == nil || *page.FirstEntryID != first || !page.More {
				t.Fatalf("unexpected forward page: %+v", page)
			}
		})
	}
	short := allocations()
	appendLater(9_990)
	if long := allocations(); long > short+24 {
		t.Fatalf("page projected later history: short=%v, long=%v", short, long)
	}
}

func TestIndexedWindowPagesStopAtExcludedPrefix(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	excluded := store.AppendMessage(viewTestMessage("user", "excluded"), "")
	first := store.AppendMessage(viewTestMessage("user", "retained"), "")
	anchor := store.AppendMessage(viewTestMessage("user", "anchor"), "")
	store.SetWindowView(SessionWindowView{LoadedEntries: 3, RetainedIDs: map[string]bool{first: true, anchor: true}})
	t.Cleanup(store.ClearWindowView)
	for _, page := range []TranscriptPage{{From: "start", Until: &excluded, Limit: 1}, {From: "end", Before: &excluded, Limit: 1}} {
		if store.TranscriptPage(page) != nil {
			t.Fatalf("accepted excluded anchor: %+v", page)
		}
	}
	allocs := func() float64 {
		return testing.AllocsPerRun(3, func() {
			for _, page := range []TranscriptPage{{From: "start", Until: &anchor, Limit: 1}, {From: "end", Before: &anchor, Limit: 1}} {
				got := store.TranscriptPage(page)
				if got == nil || len(got.Messages) != 1 || got.FirstEntryID == nil || *got.FirstEntryID != first {
					t.Fatalf("wrong retained page: %+v", got)
				}
			}
		})
	}
	short := allocs()
	for range 10_000 {
		store.AppendEntry("model_change", nil, "")
	}
	if long := allocs(); long > short+40 {
		t.Fatalf("window lookup allocations scale with newer history: short=%v, long=%v", short, long)
	}
}

func TestSparseRetainedWindowDoesNotJumpAcrossExcludedRow(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	old := store.AppendMessage(viewTestMessage("user", "older retained ID"), "")
	store.AppendMessage(viewTestMessage("user", "excluded gap"), "")
	leaf := store.AppendMessage(viewTestMessage("user", "visible"), "")
	store.SetWindowView(SessionWindowView{LoadedEntries: 3, RetainedIDs: map[string]bool{old: true, leaf: true}})
	t.Cleanup(store.ClearWindowView)
	if store.BranchContains(old) || store.TranscriptPage(TranscriptPage{From: "end", Before: &old, Limit: 1}) != nil {
		t.Fatal("accepted an anchor across the excluded gap")
	}
	if page := store.TranscriptPage(TranscriptPage{From: "start", Limit: 10}); page == nil || len(page.Messages) != 1 || *page.FirstEntryID != leaf {
		t.Fatalf("wrong sparse window page: %+v", page)
	}
}

func TestEmptyRetainedWindowHidesLoadedHistory(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	old := store.AppendMessage(viewTestMessage("user", "not retained"), "")
	store.SetWindowView(SessionWindowView{LoadedEntries: 1, RetainedIDs: map[string]bool{}})
	t.Cleanup(store.ClearWindowView)
	fresh := store.AppendMessage(viewTestMessage("user", "new append"), "")
	if branch := store.BranchView(); len(branch) != 1 || branch[0].ID != fresh || store.BranchContains(old) {
		t.Errorf("empty retained window exposed old history: %+v", branch)
	}
	for _, from := range []string{"start", "end"} {
		page := store.TranscriptPage(TranscriptPage{From: from, Limit: 10})
		if page == nil || len(page.Messages) != 1 || page.FirstEntryID == nil || *page.FirstEntryID != fresh {
			t.Errorf("%s page did not isolate the append: %+v", from, page)
		}
	}
}

func TestBranchDoesNotReindexUnrelatedRows(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	root := store.AppendEntry("model_change", nil, "")
	for range 1000 {
		store.AppendEntry("model_change", nil, "")
	}
	if err := store.BranchTo(&root); err != nil {
		t.Fatal(err)
	}
	child := store.AppendEntry("model_change", nil, "")
	if n := testing.AllocsPerRun(3, func() {
		branch := store.Branch()
		if len(branch) != 2 || branch[0].ID != root || branch[1].ID != child {
			t.Fatalf("unexpected branch: %+v", branch)
		}
	}); n > 4 {
		t.Fatalf("reading a short branch rebuilt the index: %v allocations", n)
	}
}

func TestBackwardPageLookupDoesNotWalkNewerHistory(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	first := store.AppendMessage(viewTestMessage("user", "page"), "")
	anchor := store.AppendMessage(viewTestMessage("user", "exclusive"), "")
	allocations := func() float64 {
		return testing.AllocsPerRun(3, func() {
			page := store.TranscriptPage(TranscriptPage{From: "end", Before: &anchor, Limit: 1})
			if page == nil || len(page.Messages) != 1 || *page.FirstEntryID != first || page.More {
				t.Fatalf("unexpected page: %+v", page)
			}
		})
	}
	short := allocations()
	for range 10_000 {
		store.AppendEntry("model_change", nil, "")
	}
	if long := allocations(); long > short+24 {
		t.Fatalf("before lookup allocations scale with newer history: short=%v, long=%v", short, long)
	}
	if err := store.BranchTo(&first); err != nil {
		t.Fatal(err)
	}
	store.AppendMessage(viewTestMessage("user", "other branch"), "")
	if store.BranchContains(anchor) || store.TranscriptPage(TranscriptPage{From: "end", Before: &anchor, Limit: 1}) != nil {
		t.Fatal("accepted an anchor from another branch")
	}
}

func TestBranchContainsStopsAtRecentAnchor(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	for range 1000 {
		store.AppendEntry("model_change", nil, "")
	}
	anchor := store.LeafID
	store.AppendEntry("model_change", nil, "")
	if n := testing.AllocsPerRun(3, func() {
		if !store.BranchContains(anchor) {
			t.Fatal("recent anchor is missing")
		}
	}); n > 5 {
		t.Fatalf("checking a recent anchor allocated across the branch: %v", n)
	}
}

func TestNullMessageTimestampDoesNotOverwriteLastKnownTime(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	const stamp = "2026-01-01T00:00:00Z"
	store.AppendMessage(json.RawMessage(`{"role":"assistant","content":[],"timestamp":42}`), stamp)
	store.AppendMessage(json.RawMessage(`{"role":"user","content":"send","timestamp":null}`), stamp)
	scalars := store.ScanMessageScalars()
	if scalars.MessageCount != 2 || scalars.LastTimestampMS == nil || *scalars.LastTimestampMS != 42 {
		t.Errorf("message scalars after null timestamp = %+v", scalars)
	}
	if got := store.LastUserPromptTimestamp(); got != nil {
		t.Errorf("null prompt timestamp became %d", *got)
	}
}

func TestSessionNameUsesLatestSessionWideUpdateAfterBranchSwitch(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	const stamp = "2026-01-01T00:00:00Z"
	root := store.AppendMessage(viewTestMessage("user", "root"), stamp)
	store.AppendSessionInfo("first")
	store.LeafID = root
	store.AppendMessage(viewTestMessage("user", "other branch"), stamp)
	for _, windowed := range []bool{false, true} {
		if windowed {
			store.SetWindowView(SessionWindowView{LoadedEntries: len(store.Entries), Name: store.SessionName()})
		}
		if got := store.SessionName(); got == nil || *got != "first" {
			t.Fatalf("windowed=%v: name = %v", windowed, got)
		}
	}
	store.AppendSessionInfo("second")
	if got := store.SessionName(); got == nil || *got != "second" {
		t.Fatalf("appended name = %v", got)
	}
	store.AppendSessionInfo("")
	if got := store.SessionName(); got != nil {
		t.Fatalf("cleared name = %v", *got)
	}
}

func TestSessionMessagesSmallSliceDoesNotProjectUnselectedRows(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	first := store.AppendEntry("custom_message", map[string]json.RawMessage{"content": json.RawMessage(`"first"`)}, "")
	appendRows := func(count int) {
		for range count {
			store.AppendEntry("custom_message", map[string]json.RawMessage{"content": json.RawMessage(`"later"`)}, "")
		}
	}
	appendRows(10)
	allocations := func(total int) float64 {
		return testing.AllocsPerRun(3, func() {
			page, needsPrefix := store.SessionMessagesWindowed(0, 1, func(role string) bool { return role == "custom" }, nil)
			if needsPrefix || page == nil || page.Total != total || len(page.Rows) != 1 || page.Rows[0].ID != first || page.Rows[0].Index != 0 {
				t.Fatalf("unexpected slice: %+v, needsPrefix=%v", page, needsPrefix)
			}
		})
	}
	short := allocations(11)
	appendRows(990)
	// Validation still scans stored values, but must not marshal and decode every display row.
	if long := allocations(1001); long > short+600 {
		t.Fatalf("slice projected unselected rows: short=%v, long=%v", short, long)
	}
}

func TestSessionMessagesKeepsOlderAssistantWithStaleRunningCall(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	const stamp = "2026-01-01T00:00:00Z"
	older := store.AppendMessage(json.RawMessage(`{"role":"assistant","content":[{"type":"toolCall","id":"c"}]}`), stamp)
	latest := store.AppendMessage(viewTestMessage("assistant", "later reply"), stamp)
	page, needsPrefix := store.SessionMessagesWindowed(0, 2, nil, map[string]struct{}{"c": {}})
	if needsPrefix || page == nil || page.Total != 2 || len(page.Rows) != 2 || page.Rows[0].ID != older || page.Rows[1].ID != latest {
		t.Fatalf("older assistant row removed: %#v", page)
	}
}

func TestSessionMessagesReplyElidesToolImagesWithoutEditingRows(t *testing.T) {
	row := json.RawMessage(`{"role":"toolResult","content":[{"type":"image","mimeType":"image/png","data":"abc"}]}`)
	messages := SessionMessages{Rows: []SessionMessageRow{{ID: "row", Message: row}}, Total: 1}
	raw, err := messages.IntoReply()
	if err != nil {
		t.Fatal(err)
	}
	var reply struct{ Messages []SessionMessageRow }
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Messages) != 1 || string(reply.Messages[0].Message) != `{"content":[{"data":"","elidedBytes":3,"mimeType":"image/png","type":"image"}],"role":"toolResult"}` {
		t.Fatalf("tool image not elided: %s", raw)
	}
	if string(messages.Rows[0].Message) != string(row) {
		t.Fatal("serializing the reply mutated the stored row")
	}
}

func TestCompactionProjectionSeparatesContextFromDisplay(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	const stamp = "2026-01-01T00:00:00Z"
	store.AppendMessage(json.RawMessage(`{"role":"user","content":"older"}`), stamp)
	store.AppendEntry("compaction", map[string]json.RawMessage{
		"harnessStateFingerprint": json.RawMessage(`"without a digest"`),
	}, stamp)
	wantContext := `{"role":"compactionSummary","summary":null,"tokensBefore":0,"retainedMessageCount":0,"timestamp":1767225600000}`
	if got := store.CompactedMessages(); len(got) != 1 || string(got[0]) != wantContext {
		t.Errorf("model context = %s, want [%s]", got, wantContext)
	}
	wantDisplay := `{"role":"compactionSummary","summary":null,"tokensBefore":0,"timestamp":1767225600000}`
	page := store.TranscriptPage(TranscriptPage{From: "end", Limit: 1})
	if page == nil || len(page.Messages) != 1 || string(page.Messages[0]) != wantDisplay {
		t.Errorf("display page = %#v, want %s", page, wantDisplay)
	}
}

func TestTranscriptPageUsesExclusiveAnchorToKeepToolPairTogether(t *testing.T) {
	for _, tc := range []struct {
		name, callID, resultID string
		paired                 bool
	}{
		{"valid", `,"id":"c"`, `,"toolCallId":"c"`, true},
		{"empty strings", `,"id":""`, `,"toolCallId":""`, true},
		{"invalid", "", `,"toolCallId":null`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewSessionFile(t.TempDir(), nil, 0)
			const stamp = "2026-01-01T00:00:00Z"
			first := store.AppendMessage(viewTestMessage("user", "start"), stamp)
			call := store.AppendMessage(json.RawMessage(`{"role":"assistant","content":[{"type":"toolCall"`+tc.callID+`}]}`), stamp)
			note := store.AppendMessage(viewTestMessage("user", "while running"), stamp)
			result := store.AppendMessage(json.RawMessage(`{"role":"toolResult","content":"done"`+tc.resultID+`}`), stamp)
			backFirst, backLength, forwardLast, forwardLength := call, 2, first, 1
			if !tc.paired {
				backFirst, backLength, forwardLast, forwardLength = note, 1, call, 2
			}
			for _, tc := range []struct {
				page        TranscriptPage
				first, last string
				length      int
			}{
				{TranscriptPage{From: "end", Before: &result, Limit: 1}, backFirst, note, backLength},
				{TranscriptPage{From: "start", Until: &result, Limit: 2}, first, forwardLast, forwardLength},
			} {
				page := store.TranscriptPage(tc.page)
				if page == nil || len(page.Messages) != tc.length || *page.FirstEntryID != tc.first || *page.LastEntryID != tc.last || !page.More {
					t.Errorf("%s anchor split a tool-call boundary: %#v", tc.page.From, page)
				}
			}
		})
	}
}

func TestTranscriptPageKeepsToolCallWithResult(t *testing.T) {
	p1 := "u"
	p2 := "a"
	p3 := "r"
	entries := []SessionStoreEntry{newViewTestEntry("u", "message", nil, map[string]json.RawMessage{"message": viewTestMessage("user", "hello")}), newViewTestEntry("a", "message", &p1, map[string]json.RawMessage{"message": viewTestMessage("assistant", []any{map[string]any{"type": "toolCall", "id": "c"}})}), newViewTestEntry("r", "message", &p2, map[string]json.RawMessage{"message": viewTestMessage("toolResult", "ok")}), newViewTestEntry("z", "message", &p3, map[string]json.RawMessage{"message": viewTestMessage("assistant", "done")})}
	s := &SessionFile{Entries: entries, LeafID: "z", byID: map[string]int{"u": 0, "a": 1, "r": 2, "z": 3}}
	page := s.TranscriptPage(TranscriptPage{From: "start", Limit: 2})
	if page == nil || len(page.Messages) != 1 || page.FirstEntryID == nil || *page.FirstEntryID != "u" || !page.More {
		t.Fatalf("unexpected forward page: %#v", page)
	}
	page = s.TranscriptPage(TranscriptPage{From: "end", Limit: 2})
	if page == nil || len(page.Messages) != 3 {
		t.Fatalf("expected backward page to extend for tool pair: %#v", page)
	}
	if messageRoleValue(page.Messages[0]) != "assistant" || messageRoleValue(page.Messages[1]) != "toolResult" {
		t.Fatalf("split tool pair: %#v", page.Messages)
	}
}
func TestWindowBranchAndSettingsRestore(t *testing.T) {
	old := newViewTestEntry("old", "model_change", nil, map[string]json.RawMessage{"provider": json.RawMessage(`"old"`), "modelId": json.RawMessage(`"old-model"`)})
	u := newViewTestEntry("u", "message", viewTestStringPtr("old"), map[string]json.RawMessage{"message": viewTestMessage("user", "hello")})
	n := newViewTestEntry("new", "model_change", viewTestStringPtr("u"), map[string]json.RawMessage{"provider": json.RawMessage(`"new"`), "modelId": json.RawMessage(`"new-model"`)})
	s := &SessionFile{Entries: []SessionStoreEntry{old, u, n}, LeafID: "new", byID: map[string]int{"old": 0, "u": 1, "new": 2}}
	s.SetWindowView(SessionWindowView{LoadedEntries: 2, RetainedIDs: map[string]bool{"u": true}, Model: &[2]string{"seed", "seed-model"}})
	branch := s.BranchView()
	if len(branch) != 2 || branch[0].ID != "u" {
		t.Fatalf("window branch %#v", branch)
	}
	settings := s.RestoredSettings()
	if settings.Model == nil || *settings.Model != [2]string{"new", "new-model"} || len(settings.Messages) != 0 {
		t.Fatalf("settings %#v", settings)
	}
}
func TestDurableCompactionCutUsesOnlySelectedBranch(t *testing.T) {
	store := NewSessionFile(t.TempDir(), nil, 0)
	const stamp = "2026-01-01T00:00:00Z"
	selected := store.AppendMessage(viewTestMessage("user", []any{map[string]string{"type": "text", "text": "selected branch"}}), stamp)
	store.AppendMessage(viewTestMessage("user", []any{map[string]string{"type": "text", "text": "abandoned branch"}}), stamp)
	if err := store.BranchTo(&selected); err != nil {
		t.Fatal(err)
	}
	if cut := store.DurableFirstKeptEntry(1); cut.FirstKeptEntryID != selected {
		t.Fatalf("compaction cut = %q, want selected branch %q", cut.FirstKeptEntryID, selected)
	}
}

func TestDurableCutAndWarningHydration(t *testing.T) {
	u := newViewTestEntry("u", "message", nil, map[string]json.RawMessage{"message": viewTestMessage("user", "hi")})
	a := newViewTestEntry("a", "message", viewTestStringPtr("u"), map[string]json.RawMessage{"message": viewTestMessage("assistant", []any{map[string]any{"type": "toolCall", "id": "x"}})})
	r := newViewTestEntry("r", "message", viewTestStringPtr("a"), map[string]json.RawMessage{"message": viewTestMessage("toolResult", "ok")})
	s := &SessionFile{Entries: []SessionStoreEntry{u, a, r}, LeafID: "r", byID: map[string]int{"u": 0, "a": 1, "r": 2}}
	cut := s.DurableFirstKeptEntry(1)
	if cut.FirstKeptEntryID == "r" {
		t.Fatalf("cut starts at tool result: %#v", cut)
	}
	data, _ := json.Marshal(map[string]any{"shown": true})
	warning := newViewTestEntry("w", "custom", viewTestStringPtr("r"), map[string]json.RawMessage{"customType": json.RawMessage(`"anthropic_subscription_warning_shown"`), "data": data})
	s.Entries = append(s.Entries, warning)
	s.byID["w"] = 3
	s.LeafID = "w"
	if !s.HydrateAnthropicWarningFlag() || !s.AnthropicWarningShown() {
		t.Fatal("warning flag was not hydrated")
	}
}
func viewTestStringPtr(s string) *string { return &s }
