package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
	"github.com/google/uuid"
)

func TestReviewUsageSurvivesTranscriptScan(t *testing.T) {
	row, err := json.Marshal(map[string]any{"type": "custom", "customType": "model_usage", "data": core.ModelUsage{Source: "refine_review", Provider: "openai", ModelID: "m", Usage: core.ModelTokenUsage{InputTokens: 7, OutputTokens: 5, CacheRead: 2, CacheWrite: 1, TotalTokens: 15, Cost: types.UsageCost{Total: 0.25}}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, append(row, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	got := readSessionUsage(path)
	want := SessionUsageTotals{Own: Usage{Input: 7, Output: 5, CacheRead: 2, CacheWrite: 1, TotalTokens: 15, Cost: UsageCost{Total: 0.25}}, Total: Usage{Input: 7, Output: 5, CacheRead: 2, CacheWrite: 1, TotalTokens: 15, Cost: UsageCost{Total: 0.25}}}
	if got == nil || *got != want {
		t.Fatalf("usage = %#v, want %#v", got, want)
	}
}

func TestWindowedSessionAppendsUUIDsWithoutChangingFullStoreIDs(t *testing.T) {
	dir := t.TempDir()
	full := NewSessionFile(dir, nil, 0)
	full.Path = filepath.Join(dir, "session.jsonl")
	root := full.AppendMessage(json.RawMessage(`{"role":"user","content":"hello","timestamp":1}`), NowISO())
	if len(root) != 8 {
		t.Fatalf("full store entry id = %q, want short id", root)
	}
	if err := full.Rewrite(); err != nil {
		t.Fatal(err)
	}
	windowed, err := OpenSessionFileWindowed(full.Path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(windowed.ClearWindowView)
	if _, ok := windowed.windowView(); !ok {
		t.Fatal("fixture did not open a window")
	}
	start := len(windowed.Entries)
	first := windowed.AppendThinkingLevelChange("off")
	if err := windowed.PersistAppended(start); err != nil {
		t.Fatal(err)
	}
	second, err := windowed.PersistEntry("session_state", sessionEntryFields(map[string]any{"state": map[string]string{"status": "active"}}), NowISO())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first, second} {
		parsed, err := uuid.Parse(id)
		if err != nil || parsed.Version() != 4 || parsed.String() != id {
			t.Fatalf("windowed entry id = %q, want canonical UUIDv4", id)
		}
	}
	loaded, err := OpenSessionFile(full.Path)
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.Branch(); len(got) != 3 || got[0].ID != root || got[1].ID != first || got[2].ID != second {
		t.Fatalf("reloaded branch does not retain both windowed appends: %+v", got)
	}
}

func TestWindowedSessionDoesNotRewritePartialHistory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	original := []byte(`{"type":"session","version":3,"id":"fixture","timestamp":"t","cwd":"/"}` + "\n" +
		`{"type":"message","id":"root","parentId":null,"timestamp":"t","message":{"role":"user","content":"saved","timestamp":1}}` + "\n")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFileWindowed(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.ClearWindowView)
	if _, ok := store.windowView(); !ok {
		t.Fatal("fixture did not open a window")
	}
	if err := store.Rewrite(); err == nil {
		t.Fatal("rewrite accepted a windowed store")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(original) {
		t.Fatalf("refused rewrite changed transcript: %q, %v", got, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PersistEntry("session_state", nil, "t"); err == nil {
		t.Fatal("append recreated a missing window-backed file")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) || store.LeafID != "root" {
		t.Fatalf("failed append changed state: stat error=%v, leaf=%q", err, store.LeafID)
	}
}

func TestSessionHeaderBoundedAndEntryLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	data := "{\"type\":\"session\",\"id\":\"abc\",\"timestamp\":\"2026-01-01T00:00:00.000Z\",\"cwd\":\"/tmp\"}\n" + "{\"type\":\"message\",\"id\":\"row1\",\"timestamp\":\"x\",\"message\":{\"role\":\"user\",\"content\":\"hello\"}}\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	h, ok := ReadSessionHeaderBounded(path)
	if !ok || h.ID != "abc" {
		t.Fatalf("header = %#v, %v", h, ok)
	}
	s, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Entries) != 1 || s.LeafID != "row1" {
		t.Fatalf("entries = %#v, leaf=%q", s.Entries, s.LeafID)
	}
}

func TestSessionStoreEntryRejectsOverwrittenInvalidNumber(t *testing.T) {
	var entry SessionStoreEntry
	data := []byte(`{"type":"session_info","id":"row","timestamp":"t","name":{"invalid":1e999},"name":"saved"}`)
	if err := json.Unmarshal(data, &entry); err == nil {
		t.Fatal("accepted an invalid number overwritten by a duplicate field")
	}
}

func TestSessionHeaderAndEntryPreserveUnknownFieldOrder(t *testing.T) {
	header, err := decodeSessionHeader([]byte(`{"type":"session","id":"x","timestamp":"t","cwd":"/","futureB":2,"futureA":1}`))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := SessionHeaderLine(header)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Index(string(encoded), `"futureB"`) > strings.Index(string(encoded), `"futureA"`) {
		t.Fatalf("header order changed: %s", encoded)
	}
	var entry SessionStoreEntry
	if err = json.Unmarshal([]byte(`{"type":"message","id":"m","timestamp":"t","message":{},"z":1,"a":2}`), &entry); err != nil {
		t.Fatal(err)
	}
	encoded, err = json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"type":"message","id":"m","parentId":null,"timestamp":"t","message":{},"z":1,"a":2}`; string(encoded) != want {
		t.Fatalf("entry wire bytes = %s, want %s", encoded, want)
	}
}

func seedMessageTranscript(t *testing.T, id, data string) *core.Transcripts {
	t.Helper()
	store, err := core.TranscriptsForHome(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(data), "\n")
	if err := store.Create(context.Background(), id, lines[0]); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(context.Background(), id, lines[1:]...); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestSessionMessagesQueryReadsRoleFilteredSavedTranscript(t *testing.T) {
	path := filepath.Join(t.TempDir(), "messages.jsonl")
	data := `{"type":"session","version":3,"id":"messages","timestamp":"t","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"u1","timestamp":"t","message":{"role":"user","timestamp":1,"content":"one"}}` + "\n" +
		`{"type":"message","id":"u2","parentId":"u1","timestamp":"t","message":{"role":"user","timestamp":2,"content":"two"}}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	windowed, err := OpenSessionFileWindowed(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := windowed.windowView(); !ok || windowed.MessageCount() != 2 || windowed.FirstMessage() == nil || *windowed.FirstMessage() != "one" {
		t.Fatalf("windowed session summary = %#v", windowed)
	}
	query, err := NewSessionMessagesQuery(-1, 2, []string{"{user,assistant}"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := query.ReadTranscript(seedMessageTranscript(t, "messages", data), path)
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 2 || len(result.Rows) != 1 || result.Rows[0].Index != 1 || result.Rows[0].ID != "u2" {
		t.Fatalf("query result = %#v", result)
	}
	if _, err := NewSessionMessagesQuery(0, 1, []string{"["}); err == nil {
		t.Fatal("accepted malformed role glob")
	}
}

func TestSessionMessagesRoleCountsAgreeAcrossWindowAndFullHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	data := `{"type":"session","version":3,"id":"history","timestamp":"t","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"missing","timestamp":"t","message":{"content":"skip"}}` + "\n" +
		`{"type":"message","id":"null","parentId":"missing","timestamp":"t","message":{"role":null}}` + "\n" +
		`{"type":"message","id":"number","parentId":"null","timestamp":"t","message":{"role":7}}` + "\n" +
		`{"type":"message","id":"empty","parentId":"number","timestamp":"t","message":{"role":""}}` + "\n" +
		`{"type":"message","id":"kept","parentId":"empty","timestamp":"t","message":{"role":"user"}}` + "\n" +
		`{"type":"compaction","id":"cut","parentId":"kept","timestamp":"t","summary":"summary","firstKeptEntryId":"kept","tokensBefore":1}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	window, err := OpenSessionFileWindowed(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(window.ClearWindowView)
	if _, ok := window.windowView(); !ok {
		t.Fatal("fixture did not open windowed")
	}
	full, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, store := range []*SessionFile{window, full} {
		got, needsPrefix := store.SessionMessagesWindowed(-2, 2, nil, nil)
		if needsPrefix || got == nil || got.Total != 3 || len(got.Rows) != 2 || got.Rows[0].ID != "kept" || got.Rows[0].Index != 1 || got.Rows[1].ID != "cut" {
			t.Errorf("invalid role changed slice accounting: %+v, needsPrefix=%v", got, needsPrefix)
		}
	}
}

func TestSessionMessagesReadOlderThanWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	data := `{"type":"session","version":3,"id":"history","timestamp":"t","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"old","timestamp":"t","message":{"role":"user","timestamp":1,"content":"old"}}` + "\n" +
		`{"type":"message","id":"kept","parentId":"old","timestamp":"t","message":{"role":"user","timestamp":2,"content":"kept"}}` + "\n" +
		`{"type":"compaction","id":"c","parentId":"kept","timestamp":"t","summary":"summary","firstKeptEntryId":"kept","tokensBefore":1}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	query, err := NewSessionMessagesQuery(0, 1, []string{"user"})
	if err != nil {
		t.Fatal(err)
	}
	windowed, err := OpenSessionFileWindowed(path)
	if err != nil {
		t.Fatal(err)
	}
	if query.Read(windowed, nil) != nil {
		view, ok := windowed.windowView()
		t.Fatalf("fixture did not exclude the older prefix: window=%v view=%+v entries=%+v", ok, view, windowed.Entries)
	}
	result, err := query.ReadTranscript(seedMessageTranscript(t, "history", data), path)
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 2 || len(result.Rows) != 1 || result.Rows[0].ID != "old" {
		t.Fatalf("saved result = %#v", result)
	}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "history"}, nil)
	worker.mutateCoreForTest(t, func(core *SessionCore) {
		core.Created = true
		core.Store = windowed
	})
	response := worker.HandleGetSessionMessages(json.RawMessage(`{"start":0,"limit":1,"roles":["user"]}`))
	if !response.Success {
		t.Fatalf("live response = %#v", response)
	}
	var reply struct {
		Messages []SessionMessageRow `json:"messages"`
		Total    int                 `json:"total"`
	}
	if err := json.Unmarshal(response.Data.(json.RawMessage), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Total != 2 || len(reply.Messages) != 1 || reply.Messages[0].ID != "old" {
		t.Fatalf("live result = %#v", reply)
	}
	if _, ok := windowed.windowView(); !ok {
		t.Fatal("read permanently hydrated the live session")
	}
}

func TestSessionHeaderBoundedRejectsOverlongFirstLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, append([]byte("{\"type\":\"session\",\"id\":\"abc\",\"timestamp\":\"t\",\"cwd\":\""), append(make([]byte, 520), '\n')...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadSessionHeaderBounded(path); ok {
		t.Fatal("accepted overlong header")
	}
}

func TestReadSessionInfoScansMessagesAndSessionMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "info.jsonl")
	data := "{\"type\":\"session\",\"id\":\"id1\",\"timestamp\":\"2026-01-01T00:00:00.000Z\",\"cwd\":\"/work\"}\n" +
		"{\"type\":\"session_info\",\"name\":\" title \"}\n" +
		"{\"type\":\"message\",\"id\":\"m1\",\"timestamp\":\"t\",\"message\":{\"role\":\"user\",\"content\":\"hello\"}}\n" +
		"{\"type\":\"message\",\"id\":\"m2\",\"timestamp\":\"t\",\"message\":{\"role\":\"assistant\",\"provider\":\"openai\",\"model\":\"gpt-x\",\"timestamp\":1767225600000,\"content\":\"hi\"}}\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadSessionInfo(path)
	if !ok {
		t.Fatal("session info unavailable")
	}
	if info.MessageCount != 2 || info.FirstMessage != "hello" || info.Cwd != "/work" || info.Model == nil || (*info.Model)[1] != "gpt-x" {
		t.Fatalf("unexpected session info: %#v", info)
	}
}

func TestReadSessionInfoUsesAggregateAndSubtractsAttributedChildUsageOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.jsonl")
	data := `{"type":"session","id":"usage","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"a","timestamp":"t","message":{"role":"assistant","usage":{"input":100,"output":10,"cacheRead":5,"cacheWrite":2,"totalTokens":117,"cost":{"input":1,"output":2,"cacheRead":0.5,"cacheWrite":0.2,"total":3.7}}}}` + "\n" +
		`{"type":"child_usage_attributed","id":"child-1","timestamp":"t","targetId":"a","childUsage":{"input":20,"output":2,"totalTokens":22,"cost":{"input":0.2,"output":0.4,"total":0.6}},"aggregateUsage":{"input":120,"output":12,"cacheRead":5,"cacheWrite":2,"totalTokens":139,"cost":{"input":1.2,"output":2.4,"cacheRead":0.5,"cacheWrite":0.2,"total":4.3}}}` + "\n" +
		`{"type":"child_usage_attributed","id":"child-1","timestamp":"t","targetId":"a","childUsage":{"input":20,"output":2,"totalTokens":22,"cost":{"input":0.2,"output":0.4,"total":0.6}},"aggregateUsage":{"input":130,"output":13,"cacheRead":5,"cacheWrite":2,"totalTokens":150,"cost":{"input":1.3,"output":2.6,"cacheRead":0.5,"cacheWrite":0.2,"total":4.6}}}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadSessionInfo(path)
	if !ok {
		t.Fatal("session info unavailable")
	}
	if info.Usage == nil || info.Usage.InputTokens != 117 || info.Usage.OutputTokens != 11 || info.Usage.Cost < 3.999 || info.Usage.Cost > 4.001 {
		t.Fatalf("usage = %#v", info.Usage)
	}
}

func TestReadSessionInfoIncludesBilledSummaryAndModelUsageRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "billed.jsonl")
	data := `{"type":"session","id":"billed","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"a","timestamp":"t","message":{"role":"assistant","usage":{"input":100,"output":10,"totalTokens":110,"cost":{"total":1}}}}` + "\n" +
		`{"type":"compaction","id":"c","timestamp":"t","usage":{"input":10,"output":2,"totalTokens":12,"cost":{"total":0.2}}}` + "\n" +
		`{"type":"custom","id":"u","timestamp":"t","customType":"model_usage","data":{"provider":"openai","modelId":"gpt-x","usage":{"input":5,"output":1,"totalTokens":6,"cost":{"total":0.1}}}}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadSessionInfo(path)
	if !ok {
		t.Fatal("session info unavailable")
	}
	if info.Usage == nil || info.Usage.InputTokens != 115 || info.Usage.OutputTokens != 13 || info.Usage.Cost < 1.299 || info.Usage.Cost > 1.301 {
		t.Fatalf("usage = %#v", info.Usage)
	}
}

func TestReadSessionInfoResumesAppendedCompleteLinesAndDoesNotCacheTornTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resume.jsonl")
	header := `{"type":"session","id":"resume","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n"
	first := `{"type":"message","id":"m1","timestamp":"t","message":{"role":"user","timestamp":1767225600000,"content":"first"}}` + "\n"
	if err := os.WriteFile(path, []byte(header+first), 0600); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadSessionInfo(path)
	if !ok || info.MessageCount != 1 {
		t.Fatalf("initial info %#v %v", info, ok)
	}
	oldOffset := sessionInfoCache.states[path].offset
	torn := `{"type":"message","id":"m2","timestamp":"t","message":{"role":"user","timestamp":1767225601000,"content":"second"}}`
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString(torn); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	info, ok = ReadSessionInfo(path)
	if !ok || info.MessageCount != 2 || info.FirstMessage != "first" {
		t.Fatalf("torn info %#v %v", info, ok)
	}
	if got := sessionInfoCache.states[path].offset; got != oldOffset {
		t.Fatalf("torn tail advanced durable cursor: %d -> %d", oldOffset, got)
	}
	f, err = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString("\n"); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	info, ok = ReadSessionInfo(path)
	if !ok || info.MessageCount != 2 {
		t.Fatalf("completed info %#v %v", info, ok)
	}
	if sessionInfoCache.states[path].offset <= oldOffset {
		t.Fatal("appended complete line was not folded into cache")
	}
}

func TestReadSessionInfoInvalidatesSameSizeRewrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rewrite.jsonl")
	header := `{"type":"session","id":"rewrite","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n"
	row := `{"type":"message","id":"m1","timestamp":"t","message":{"role":"user","timestamp":1767225600000,"content":"first"}}` + "\n"
	if err := os.WriteFile(path, []byte(header+row), 0600); err != nil {
		t.Fatal(err)
	}
	if info, ok := ReadSessionInfo(path); !ok || info.FirstMessage != "first" {
		t.Fatalf("initial scan %#v %v", info, ok)
	}
	rewritten := strings.Replace(row, "first", "other", 1)
	if len(rewritten) != len(row) {
		t.Fatal("test rewrite changed byte length")
	}
	if err := os.WriteFile(path, []byte(header+rewritten), 0600); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadSessionInfo(path)
	if !ok || info.FirstMessage != "other" {
		t.Fatalf("stale cached scan %#v %v", info, ok)
	}
}

func TestSameSessionCWDCanonicalizesExistingPathsAndFallsBackToRaw(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "work")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(target, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if !sameSessionCWD(target, alias) {
		t.Fatal("equivalent canonical paths did not match")
	}
	missing := filepath.Join(target, "not-created")
	if sameSessionCWD(target, missing) {
		t.Fatal("nonexistent cwd matched an existing canonical path")
	}
	if !sameSessionCWD(missing, missing) {
		t.Fatal("equal raw paths did not match when canonicalization failed")
	}
}

func TestReadSessionInfoRejectsMissingHeaderAndIncompleteModelChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invalid-info.jsonl")
	for _, data := range []string{
		`{"type":"message","id":"m","timestamp":"t","message":{"role":"user","content":"hello"}}` + "\n",
		`{"type":"session","id":"x","timestamp":"t","cwd":"/"}` + "\n" + `{"type":"model_change","id":"change","timestamp":"t","modelId":"gpt-x"}` + "\n",
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, ok := ReadSessionInfo(path); ok {
			t.Fatalf("accepted invalid info transcript: %s", data)
		}
	}
}

func TestInfoSidecarResumesAppendedSessionAcrossCacheRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sidecar-append.jsonl")
	header := `{"type":"session","id":"append","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n"
	first := `{"type":"message","id":"m1","timestamp":"t","message":{"role":"user","timestamp":1767225600000,"content":"first"}}` + "\n"
	if err := os.WriteFile(path, []byte(header+first), 0600); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadSessionInfo(path)
	if !ok || info.MessageCount != 1 {
		t.Fatalf("initial info %#v %v", info, ok)
	}
	oldOffset := sessionInfoCache.states[path].offset
	stat, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := fileDeviceInode(stat); !ok {
		t.Skip("filesystem does not expose file identity")
	}
	sessionInfoCache.Lock()
	dropSessionInfoLocked(path)
	sessionInfoCache.Unlock()
	second := `{"type":"message","id":"m2","parentId":"m1","timestamp":"t","message":{"role":"assistant","timestamp":1767225601000,"content":"second"}}` + "\n"
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString(second); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	f, err = os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	info, behind := readSessionInfoHandle(f, path)
	f.Close()
	if info.MessageCount != 2 || info.Modified != "2026-01-01T00:00:01.000Z" || !behind {
		t.Fatalf("resumed info %#v behind=%v", info, behind)
	}
	if sessionInfoCache.states[path].offset <= oldOffset {
		t.Fatal("append was not folded from persisted offset")
	}
}

func TestInfoSidecarMissingUsageCostFallsBackToFullScan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing-cost.jsonl")
	data := `{"type":"session","id":"session","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"m1","timestamp":"t","message":{"role":"assistant","timestamp":1767225600000,"usage":{"input":7,"cost":{"total":2}}}}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	cold, ok := ReadSessionInfo(path)
	if !ok || cold.Usage == nil || cold.Usage.Cost != 2 {
		t.Fatalf("cold info = %#v, ok=%v", cold, ok)
	}
	sidecarPath := sessionInfoSidecarPath(path)
	raw, err := os.ReadFile(sidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	var sidecar map[string]json.RawMessage
	var state, acc, row, usage map[string]json.RawMessage
	var rows []json.RawMessage
	if json.Unmarshal(raw, &sidecar) != nil || json.Unmarshal(sidecar["state"], &state) != nil ||
		json.Unmarshal(state["acc"], &acc) != nil || json.Unmarshal(acc["usageRows"], &rows) != nil ||
		json.Unmarshal(rows[0], &row) != nil || json.Unmarshal(row["usage"], &usage) != nil {
		t.Fatal("invalid sidecar")
	}
	delete(usage, "cost")
	row["usage"], _ = json.Marshal(usage)
	rows[0], _ = json.Marshal(row)
	acc["usageRows"], _ = json.Marshal(rows)
	state["acc"], _ = json.Marshal(acc)
	sidecar["state"], _ = json.Marshal(state)
	raw, err = json.Marshal(sidecar)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sidecarPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	sessionInfoCache.Lock()
	dropSessionInfoLocked(path)
	sessionInfoCache.Unlock()
	if LoadInfoSidecar(path) {
		t.Fatal("sidecar with missing usage cost was accepted")
	}
	got, ok := ReadSessionInfo(path)
	if !ok || got.Usage == nil || !reflect.DeepEqual(got.Usage, cold.Usage) {
		t.Fatalf("fallback info = %#v, want %#v", got, cold)
	}
}

func TestInfoSidecarRestoresCertifiedAccumulator(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sidecar.jsonl")
	data := `{"type":"session","id":"sidecar","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"m1","timestamp":"t","message":{"role":"user","timestamp":1767225600000,"content":"persisted"}}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	// Let the first scan update access time without changing content or mtime.
	if err := os.Chtimes(path, time.Unix(1, 0), time.Now()); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadSessionInfo(path)
	if !ok || info.FirstMessage != "persisted" {
		t.Fatalf("initial info %#v %v", info, ok)
	}
	if _, err := os.Stat(sessionInfoSidecarPath(path)); err != nil {
		t.Fatalf("sidecar was not persisted: %v", err)
	}
	sessionInfoCache.Lock()
	dropSessionInfoLocked(path)
	sessionInfoCache.Unlock()
	if !LoadInfoSidecar(path) {
		t.Fatal("valid sidecar was not restored")
	}
	restored, ok := ReadSessionInfo(path)
	if !ok || restored.FirstMessage != "persisted" {
		t.Fatalf("restored info %#v %v", restored, ok)
	}
	sessionInfoCache.Lock()
	dropSessionInfoLocked(path)
	sessionInfoCache.Unlock()
	if err := os.Remove(sessionInfoSidecarPath(path)); err != nil {
		t.Fatal(err)
	}
}

func TestReadSessionInfoBilledTypeKeyIsCaseSensitive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "billed-type.jsonl")
	data := `{"type":"session","id":"billed","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" +
		`{"Type":"compaction","id":"a","timestamp":"t","usage":{"input":100}}` + "\n" +
		`{"type":"compaction","Type":123,"id":"b","timestamp":"t","usage":{"input":7}}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadSessionInfo(path)
	if !ok || info.Usage == nil || info.Usage.InputTokens != 7 {
		t.Fatalf("info = %#v, want billed input 7", info)
	}
}
